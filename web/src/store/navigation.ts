// The browser's history follows the screen. Nothing that changes the screen
// knows of it: after a change, the entry the browser is on is held against what
// is shown, and put right one step at a time.
//
// - Another screen gets an entry, so that going back leads to the one before.
// - What changes within a screen takes its entry over: which of two panes is
//   looked at, the place on the new-session screen.
// - The parts of the settings stand beside each other on a desktop, and have
//   one entry. On a phone each is opened from the list of them.
// - What was closed has no entry any more: the browser goes back to the screen
//   it was opened from, if that is what shows then, or else what shows takes
//   the entry over.
// - On a phone, whatever covers the screen has an entry of its own: going back
//   closes that first.
//
// Measured in Chromium, Firefox and WebKit: history.go() ends later, with a
// popstate, or with nothing when there is no such entry. What is written
// meanwhile lands on the entry that is being left or stops the move, and a
// second go() may be dropped. So nothing is written while one is on its way.
import { flushSync } from "react-dom";
import { allTabs, focusedTab, focusedView, visibleKeys } from "../lib/pane-layout";
import { openCovers, watchCovers, type Cover } from "../ui/covers";
import { useAppStore } from "./app-store";
import { titleScreen } from "./page-title";
import { sessionSurvival } from "./removed-sessions";
import { addressOf, parseRoute, routeOf, type Route } from "./route";
import { toast } from "./toast-store";
import { useUI } from "./ui-store";

export interface NavigationEnv {
  history: Pick<History, "state" | "pushState" | "replaceState" | "go">;
  location: { readonly href: string };
  /** Calls `arrived` when the browser has gone to another entry. Returns what ends that. */
  listen: (arrived: () => void) => () => void;
  /** Below the desktop breakpoint, where covers fill the screen. */
  phone: () => boolean;
  /** The user has just pressed something in the page. */
  pressed: () => boolean;
}

/** An entry of the history. All but the address is in its state, which a reload keeps. */
interface Entry {
  address: string;
  /** Its place among the entries of this tab. */
  i: number;
  /** How many covers lie over the screen here. */
  depth: number;
  /** The address of the entry before. */
  from: string;
}

/** What is on screen, as far as the history goes. */
interface Seen {
  route: Route;
  address: string;
  /** Of the session: its tab, the open ones, and the sessions in sight. */
  tab: string;
  tabs: string[];
  visible: string[];
  phone: boolean;
}

/** How often is looked after a go() that was not heard of, and how many times before it is given up. */
const LOOK_MS = 1000;
const LOOKS = 10;

/** The address that takes the entry of the screen before over, whatever it is. */
let taking = "";

/** Runs what leads to a screen that takes the place of this one: going back does not return here. */
export function replacing(run: () => void) {
  run();
  const route = routeOf(useUI.getState());
  taking = route ? addressOf(route) : "";
}

/** The address the user went back or forward to, until another one is written. */
let returned = "";

/** Whether the screen that shows was gone back to, and not opened anew. */
export function cameBack(): boolean {
  const route = routeOf(useUI.getState());
  return route !== null && addressOf(route) === returned;
}

/** Goes to the screen before this one, if it knows of any. */
let previous = () => false;

let writeNow = () => {};

/** Writes the address of what shows at once, for a reload that comes right after a change: it would lead to the screen before. */
export function settleAddress() {
  writeNow();
}

/** What a button "돌아가기" does: back to where its screen was opened from; to 전체 프로젝트 when that is not known. */
export function goBack() {
  if (!previous()) useUI.getState().openOverview();
}

/** How the screen `now` came out of `was`. */
function change(was: Seen, now: Seen): "opened" | "within" | "closed" {
  const a = was.route;
  const b = now.route;
  if (a.view === "session") {
    if (!now.tabs.includes(was.tab)) return "closed";
    if (b.view !== "session") return "opened";
    // From a sub-agent to the session whose tab it is in.
    if (was.tab === now.tab && b.session === now.tab) return "closed";
    // From one pane to the other.
    return was.visible.includes(b.session) ? "within" : "opened";
  }
  if (a.view === "work" && b.view === "work") {
    if (a.item && !b.item && a.tab === b.tab) return "closed";
    // The note that was new has been saved.
    return a.item?.kind === "note" && !a.item.id && b.item?.kind === "note" ? "within" : "opened";
  }
  // A session's usage is opened from somewhere. Which Projects are counted is a filter.
  if (a.view === "usage" && b.view === "usage" && a.session !== b.session) return b.session ? "opened" : "closed";
  if (a.view === "project" && b.view === "project" && a.project !== b.project) return "opened";
  // On a phone the settings have a list of their parts, where each is opened from.
  if (now.phone && (a.view === "settings" || a.view === "project") && a.view === b.view && !a.part !== !b.part) return b.part ? "opened" : "closed";
  return a.view === b.view ? "within" : "opened";
}

type Step =
  /** `shows`: the entry there is that of what shows now. */
  { go: number; shows?: true } | { write: "push" | "replace"; to: Entry };

/** The next step to an entry that says what is shown; null when this one does. */
function stepTo(now: Seen, was: Seen, entry: Entry, covers: number, take: boolean): Step | null {
  const { address } = now;
  const { i, depth, from } = entry;
  if (address === entry.address) {
    if (covers < depth) return { go: covers - depth };
    return covers > depth ? { write: "push", to: { address, i: i + 1, depth: depth + 1, from: address } } : null;
  }
  const how = take ? "within" : change(was, now);
  if (how === "opened") {
    if (depth === 0) return { write: "push", to: { address, i: i + 1, depth: 0, from: entry.address } };
    // Opened from a cover, which closed: the new screen gets its entry.
    return depth === 1 ? { write: "replace", to: { address, i, depth: 0, from } } : { go: 1 - depth };
  }
  if (depth > 0) return { go: -depth };
  return how === "closed" && from === address ? { go: -1, shows: true } : { write: "replace", to: { address, i, depth: 0, from } };
}

const isPlace = (v: unknown): v is number => typeof v === "number" && Number.isInteger(v) && v >= 0;

/** Keeps the browser's history to what is shown, from now on. Returns what ends that. */
export function startNavigation(env: NavigationEnv = browser()): () => void {
  /** Covers that came up because the user went back: a question before something closes. They get no entry. */
  const questions = new WeakSet<Cover>();
  let was: Seen | null = null;
  /** The place a go() of ours is on its way to. */
  let going: number | null = null;
  let waiting: ReturnType<typeof setInterval> | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let entry: Entry = { address: "", i: 0, depth: 0, from: "" };

  function look(): Seen | null {
    const ui = useUI.getState();
    const route = routeOf(ui);
    if (!route) return null;
    const { layout } = ui;
    const phone = env.phone();
    return { route, address: addressOf(route), tab: focusedTab(layout), tabs: allTabs(layout), visible: phone ? [focusedView(layout)] : visibleKeys(layout), phone };
  }
  const counted = () => (env.phone() ? openCovers().filter((cover) => !questions.has(cover)).length : 0);

  /** False when the browser refuses (WebKit takes 100 in 10 seconds): the entry stays behind until the next change. */
  function write(how: "push" | "replace", next: Entry): boolean {
    const state = { i: next.i, depth: next.depth, from: next.from };
    try {
      if (how === "push") env.history.pushState(state, "", next.address);
      else env.history.replaceState(state, "", next.address);
    } catch {
      return false;
    }
    entry = next;
    returned = "";
    return true;
  }

  /** Reads the entry the browser is on. One that is not ours becomes the one at `place`: a # was typed after the address. */
  function read(place: number) {
    const state = env.history.state as Partial<Entry> | null;
    const route = parseRoute(env.location.href);
    const address = route ? addressOf(route) : "";
    if (isPlace(state?.i) && isPlace(state.depth) && typeof state.from === "string") {
      entry = { address, i: state.i, depth: state.depth, from: state.from };
      return;
    }
    entry = { address, i: place, depth: 0, from: "" };
    write("replace", { ...entry, address: address || "/" });
  }

  function go(by: number) {
    going = entry.i + by;
    let looks = 0;
    clearInterval(waiting);
    waiting = setInterval(() => {
      if ((env.history.state as Partial<Entry> | null)?.i === going) return arrived();
      if (++looks < LOOKS) return;
      // There is no such entry. This one is the first, then.
      ended();
      entry = { ...entry, depth: 0, from: "" };
      write("replace", entry);
      settle();
    }, LOOK_MS);
    env.history.go(by);
  }
  function ended() {
    going = null;
    clearInterval(waiting);
  }

  function settle() {
    while (going === null) {
      const now = look();
      if (!now) return;
      const covers = counted();
      const step = stepTo(now, was ?? now, entry, covers, taking === now.address);
      // Chrome passes over an entry that was added without a press: a cover that came by itself gets none.
      if (!step || (now.address === entry.address && covers > entry.depth && !env.pressed())) {
        was = now;
        taking = "";
        titleScreen(now.route.view);
        return;
      }
      if ("go" in step) {
        // What is opened until it gets there is opened from there.
        if (step.shows) was = now;
        return go(step.go);
      }
      if (!write(step.write, step.to)) return;
    }
  }
  /** Once what the change opens or closes is there, and all that changes along with it. */
  function soon() {
    timer ??= setTimeout(() => {
      timer = undefined;
      settle();
    }, 0);
  }

  function arrived() {
    const left = entry;
    read(left.i + 1);
    // Heard late: it was seen already.
    if (entry.i === left.i) return;
    const ours = entry.i === going;
    ended();
    if (ours) return settle();
    // The user went back or forward.
    const same = look()?.address === entry.address;
    // What stays open keeps its screen, and its entry: another would be passed over in Chrome.
    if (!uncover(same ? entry.depth : 0, same)) return go(left.i - entry.i);
    const route = same ? null : parseRoute(entry.address);
    // Where that leads to has this entry, also when it is another screen because something is gone.
    if (route) {
      returned = entry.address;
      replacing(() => showRoute(route));
    }
    settle();
  }

  /**
   * Has what lies over the screen close, from the top, until `depth` of it are
   * left: on the same screen only what has entries. False when something stays,
   * as a dialog does that asks first. Its question is not closed along with it.
   */
  function uncover(depth: number, same: boolean): boolean {
    const over = () => (same ? counted() : openCovers().length);
    if (over() <= depth) return true;
    const open = [...openCovers()];
    const top = open[open.length - 1];
    const asked = questions.has(top) ? [top] : open.filter((cover) => !questions.has(cover)).slice(depth).reverse();
    flushSync(() => asked.forEach((cover) => cover.close()));
    for (const cover of openCovers()) if (!open.includes(cover)) questions.add(cover);
    return over() <= depth;
  }

  previous = () => {
    if (going !== null || !entry.from) return false;
    // As the browser's own button does.
    env.history.go(-1);
    return true;
  };
  writeNow = settle;
  read(0);
  const stops = [
    env.listen(arrived), useUI.subscribe(soon), watchCovers(soon),
    () => { previous = () => false; writeNow = () => {}; },
  ];
  // The first screen gets the entry that the page was opened with.
  settle();
  return () => {
    stops.forEach((stop) => stop());
    clearTimeout(timer);
    ended();
  };
}

function browser(): NavigationEnv {
  const narrow = window.matchMedia("(max-width: 767.98px)");
  return {
    history: window.history,
    location: window.location,
    listen(arrived) {
      window.addEventListener("popstate", arrived);
      return () => window.removeEventListener("popstate", arrived);
    },
    phone: () => narrow.matches,
    pressed: () => navigator.userActivation?.isActive ?? true,
  };
}

/** Shows the screen of an address; 전체 프로젝트, with the reason, when what it names is gone. */
export function showRoute(route: Route) {
  const ui = useUI.getState();
  const { projects, providers, listed } = useAppStore.getState();
  const gone = (title: string, detail: string) => {
    ui.openOverview();
    toast(title, "error", detail);
  };
  const noProject = () => gone("프로젝트를 찾을 수 없습니다", "등록을 해제한 프로젝트일 수 있습니다.");
  switch (route.view) {
    case "session": {
      // One whose Provider has listed nothing yet is opened and waited for, as after a reload.
      const exists = sessionSurvival(listed.map((s) => s.key), providers.map((p) => p.id));
      if (!exists(route.session)) return gone("세션을 찾을 수 없습니다", "지운 세션이거나, 등록을 해제한 Provider의 세션일 수 있습니다.");
      return ui.openSession(route.session);
    }
    case "new": {
      const project = projects.find((p) => p.id === route.project);
      if (route.project && !project) return noProject();
      return ui.openDraftSession(project?.id, project?.workspaces.find((w) => w.id === route.workspace)?.id);
    }
    case "work":
      if (route.item && !projects.some((p) => p.id === route.item?.project)) return noProject();
      return ui.openWork(route.tab, route.item);
    case "running":
    case "attention":
    case "review":
      return ui.openCollection(route.view);
    case "schedules":
      return ui.openSchedules();
    case "usage": {
      // A session that was deleted still has its usage.
      const { session, budget } = route;
      const registered = route.projects.filter((id) => projects.some((p) => p.id === id));
      if (route.projects.length > 0 && registered.length === 0) return noProject();
      return ui.openUsage({ session, projects: registered, budget });
    }
    case "diagnostics":
      return ui.openDiagnostics();
    case "providers": {
      const known = !route.provider || providers.some((p) => p.id === route.provider);
      ui.openProviders(known ? route.provider : "");
      if (!known) toast("Provider를 찾을 수 없습니다", "error", "등록을 해제한 Provider일 수 있습니다.");
      return;
    }
    case "settings":
      return ui.openSettings(route.part);
    case "project":
      if (!projects.some((p) => p.id === route.project)) return noProject();
      return ui.openProjectSettings(route.project, route.part);
    default:
      return ui.openOverview();
  }
}
