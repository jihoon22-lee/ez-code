// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { sessionState } from "../../tests/session-state";
import type { Project, Provider, Session } from "../lib/types";
import { openCovers, type Cover } from "../ui/covers";
import { useAppStore } from "./app-store";
import { cameBack, goBack, replacing, settleAddress, startNavigation } from "./navigation";
import { useToasts } from "./toast-store";
import { useUI } from "./ui-store";

const session = (id: string, parentNative?: string) =>
  ({ key: `oc~${id}`, native: id, provider: "oc", parentNative, project: "p", workspace: "w", title: id, status: "idle", updated: 1 }) as Session;
const project = { id: "p", name: "결제", workspaces: [{ id: "w" }, { id: "w2" }] } as unknown as Project;
const ui = () => useUI.getState();

/**
 * A browser's history, as measured: go() ends later with a popstate, or with
 * nothing when there is no such entry. Firefox drops a move when something is
 * written meanwhile, and WebKit a second go(): both are mistakes here.
 */
function browser(start = "/", before: { href: string; state: unknown }[] = []) {
  let entries: { href: string; state: unknown; title?: string }[] = [...before, { href: start, state: null }];
  let at = entries.length - 1;
  let moving = false;
  const listeners = new Set<() => void>();
  const world = {
    phone: false,
    pressed: true,
    /** Writes throw. */
    refuse: false,
    /** go() does nothing. */
    stuck: false,
    /** go() ends without a popstate. */
    silent: false,
    mistakes: [] as string[],
    writes: 0,
    /** Steps by the page itself. */
    moves: 0,
  };
  // The entry the browser is on is called what the page was last called on it.
  const named = () => void (entries[at].title = document.title);
  const move = (by: number, ours: boolean) => {
    named();
    if (ours && moving) world.mistakes.push("go() while one is on its way");
    if (ours) world.moves++;
    moving = true;
    setTimeout(() => {
      moving = false;
      if (world.stuck || by === 0 || !entries[at + by]) return;
      at += by;
      if (!world.silent) listeners.forEach((listener) => listener());
    }, 20);
  };
  const write = (state: unknown, url: string) => {
    if (moving) world.mistakes.push(`${url} written while the browser moves`);
    if (world.refuse) throw new DOMException("too many", "SecurityError");
    world.writes++;
    return { href: url, state: structuredClone(state) };
  };
  return Object.assign(world, {
    env: {
      history: {
        get state() {
          return entries[at].state;
        },
        pushState: (state: unknown, _: string, url: string) => {
          named();
          entries = [...entries.slice(0, at + 1), write(state, url)];
          at++;
        },
        replaceState: (state: unknown, _: string, url: string) => {
          entries[at] = write(state, url);
        },
        go: (by: number) => move(by, true),
      } as Pick<History, "state" | "pushState" | "replaceState" | "go">,
      location: {
        get href() {
          return new URL(entries[at].href, "http://localhost:5173").href;
        },
      },
      listen: (arrived: () => void) => {
        listeners.add(arrived);
        return () => void listeners.delete(arrived);
      },
      phone: () => world.phone,
      pressed: () => world.pressed,
    },
    /** The addresses, the one the browser is on in brackets. */
    list: () => entries.map(({ href }, i) => (i === at ? `[${href}]` : href)).join(" "),
    /** What the browser's list of them says. */
    titles: () => {
      named();
      return entries.map(({ title }) => title);
    },
    /** The user's own button. */
    back: async (by = 1) => {
      move(-by, false);
      await settled();
    },
    forward: async () => {
      move(1, false);
      await settled();
    },
    /** A # typed after the address. */
    hash: async () => {
      entries = [...entries.slice(0, at + 1), { href: `${entries[at].href}#x`, state: null }];
      at++;
      listeners.forEach((listener) => listener());
      await settled();
    },
    entries: () => structuredClone(entries.slice(0, at + 1)),
    /** A popstate about the entry the browser is on. */
    popstate: () => listeners.forEach((listener) => listener()),
  });
}

const settled = () => vi.advanceTimersByTimeAsync(300);
let stop = () => {};
let used: ReturnType<typeof browser>;

/** Starts on `start`; what was there before the page was loaded comes first. */
async function begin(start = "/", before: { href: string; state: unknown }[] = [], world: { phone?: boolean } = {}) {
  used = Object.assign(browser(start, before), world);
  stop = startNavigation(used.env);
  await settled();
  return used;
}

async function press(run: () => void) {
  run();
  await settled();
}

/** Something that lies over the screen, as useCover reports it. */
function cover(close?: () => void) {
  const list = openCovers() as Cover[];
  const item: Cover & { gone: () => void } = {
    close: () => (close ? close() : item.gone()),
    gone: () => {
      list.splice(list.indexOf(item), 1);
      // The watchers are told as the hook does, through a hook-free door: the store.
      useUI.setState({});
    },
  };
  list.push(item);
  useUI.setState({});
  return item;
}

beforeEach(() => {
  vi.useFakeTimers();
  useAppStore.setState({
    ...sessionState([session("a"), session("b"), session("c"), session("a-sub", "a")]),
    projects: [project],
    providers: [{ id: "oc" } as Provider],
  });
  useToasts.setState({ items: [] });
  ui().closeAllTabs();
  ui().openWork("list");
  ui().openOverview();
});

afterEach(() => {
  stop();
  vi.clearAllTimers();
  vi.useRealTimers();
  (openCovers() as Cover[]).length = 0;
  expect(used.mistakes).toEqual([]);
});

describe("the screens", () => {
  it("each get an entry, and going back and forward shows them again", async () => {
    const b = await begin();
    expect(b.list()).toBe("[/?view=overview]");
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openWork("board"));
    await press(() => ui().openSession("oc~b"));
    expect(b.list()).toBe("/?view=overview /?session=oc~a /?view=work&tab=board [/?session=oc~b]");
    await b.back();
    expect(ui()).toMatchObject({ mainView: "work", workTab: "board" });
    await b.back();
    expect(ui().mainView).toBe("session");
    expect(ui().layout.left.active).toBe("oc~a");
    await b.back();
    expect(ui().mainView).toBe("overview");
    await b.forward();
    expect(ui().layout.left.active).toBe("oc~a");
    expect(b.list()).toBe("/?view=overview [/?session=oc~a] /?view=work&tab=board /?session=oc~b");
  });

  it("have their names in the browser's list of them, and nothing of what is on them", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openSchedules());
    await press(() => ui().openSession("oc~b"));
    const names = ["전체 프로젝트", "세션", "예약", "세션"].map((name) => `${name} · ez-code`);
    expect(b.titles()).toEqual(names);
    await b.back(2);
    expect(document.title).toBe(names[1]);
    await b.forward();
    expect(document.title).toBe(names[2]);
    expect(b.titles()).toEqual(names);
  });

  it("are told apart only by what the address says", async () => {
    const b = await begin();
    const { writes } = b;
    await press(() => ui().setLeftSidebarOpen(false));
    await press(() => ui().setWorkProject("p"));
    await press(() => ui().openOverview());
    expect(b.writes).toBe(writes);
  });

  it("several changes at once make one entry", async () => {
    const b = await begin();
    await press(() => {
      ui().openDiagnostics();
      ui().openUsage();
      ui().openSession("oc~a");
    });
    expect(b.list()).toBe("/?view=overview [/?session=oc~a]");
  });

  it("jumping over several shows the one the browser is on", async () => {
    const b = await begin();
    await press(() => ui().openUsage());
    await press(() => ui().openDiagnostics());
    await press(() => ui().openSchedules());
    await b.back(3);
    expect(ui().mainView).toBe("overview");
    expect(b.list()).toBe("[/?view=overview] /?view=usage /?view=diagnostics /?view=schedules");
  });
});

describe("what changes within a screen takes its entry over", () => {
  it("the one of two panes that is looked at", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openSession("oc~b", "other"));
    expect(b.list()).toBe("/?view=overview /?session=oc~a [/?session=oc~b]");
    await press(() => ui().setFocusedPane("left"));
    await press(() => ui().setFocusedPane("right"));
    await press(() => ui().setFocusedPane("left"));
    expect(b.list()).toBe("/?view=overview /?session=oc~a [/?session=oc~a]");
  });

  it("the place of the new-session screen", async () => {
    const b = await begin();
    await press(() => ui().openDraftSession("p"));
    await press(() => ui().openDraftSession("p", "w2"));
    expect(b.list()).toBe("/?view=overview [/?view=new&project=p&workspace=w2]");
    await b.back();
    await b.forward();
    expect(ui()).toMatchObject({ mainView: "draft", draftProjectId: "p", draftWorkspaceId: "w2" });
  });

  it("which Projects are counted, and the Provider that is pointed out", async () => {
    const b = await begin();
    await press(() => ui().openUsage({ budget: true }));
    await press(() => ui().openUsage({ projects: ["p"], budget: true }));
    expect(b.list()).toBe("/?view=overview [/?view=usage&project=p&budget=1]");
    await press(() => ui().openProviders());
    await press(() => ui().openProviders("oc"));
    expect(b.list()).toBe("/?view=overview /?view=usage&project=p&budget=1 [/?view=providers&provider=oc]");
    await b.back();
    expect(ui().usageOf).toEqual({ projects: ["p"], budget: true });
    await b.forward();
    expect(ui().providerShown).toEqual({ id: "oc" });
  });

  it("a note that was being written and is saved", async () => {
    const b = await begin();
    await press(() => ui().openWork("notes"));
    await press(() => ui().showWorkItem({ kind: "note", project: "p", id: "" }));
    expect(b.list()).toBe("/?view=overview /?view=work&tab=notes [/?view=work&tab=notes&project=p&note=new]");
    await press(() => ui().showWorkItem({ kind: "note", project: "p", id: "n1" }));
    expect(b.list()).toBe("/?view=overview /?view=work&tab=notes [/?view=work&tab=notes&project=p&note=n1]");
  });

  it("the session that was started on the new-session screen", async () => {
    const b = await begin();
    await press(() => ui().openDraftSession("p"));
    await press(() => replacing(() => ui().openSession("oc~c")));
    expect(b.list()).toBe("/?view=overview [/?session=oc~c]");
    await press(() => ui().openSession("oc~a"));
    expect(b.list()).toBe("/?view=overview /?session=oc~c [/?session=oc~a]");
  });

  it("but not the next screen, when nothing came of it", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    replacing(() => ui().openSession("oc~a"));
    await press(() => ui().openSession("oc~b"));
    expect(b.list()).toBe("/?view=overview /?session=oc~a [/?session=oc~b]");
  });
});

describe("what was closed has no entry any more", () => {
  it("a tab: back to where it was opened from", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openSession("oc~b"));
    await press(() => ui().closeTab("oc~b"));
    expect(ui().layout.left.active).toBe("oc~a");
    expect(b.list()).toBe("/?view=overview [/?session=oc~a] /?session=oc~b");
    await press(() => ui().closeTab("oc~a"));
    expect(ui().mainView).toBe("overview");
    expect(b.list()).toBe("[/?view=overview] /?session=oc~a /?session=oc~b");
  });

  it("a tab opened from elsewhere: what shows then takes its entry", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openUsage());
    await press(() => ui().openSession("oc~b"));
    await press(() => ui().closeTab("oc~b"));
    expect(b.list()).toBe("/?view=overview /?session=oc~a /?view=usage [/?session=oc~a]");
    await b.back();
    expect(ui().mainView).toBe("usage");
  });

  it("a tab that is not looked at: nothing changes", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openSession("oc~b"));
    const { writes } = b;
    await press(() => ui().closeTab("oc~a"));
    expect(b.writes).toBe(writes);
    expect(b.list()).toBe("/?view=overview /?session=oc~a [/?session=oc~b]");
  });

  it("a session that was deleted", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openSession("oc~b"));
    await press(() => {
      const rest = [session("a"), session("c")];
      useAppStore.setState(sessionState(rest));
      ui().pruneSessions(rest.map((s) => s.key));
    });
    expect(b.list()).toBe("/?view=overview [/?session=oc~a] /?session=oc~b");
  });

  it("the work of a sub-agent", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().selectSubAgent("oc~a", "oc~a-sub"));
    expect(b.list()).toBe("/?view=overview /?session=oc~a [/?session=oc~a-sub]");
    await press(() => ui().selectSubAgent("oc~a", null));
    expect(b.list()).toBe("/?view=overview [/?session=oc~a] /?session=oc~a-sub");
    await b.forward();
    expect(ui().layout.views["oc~a"]).toBe("oc~a-sub");
  });

  it("a task", async () => {
    const b = await begin();
    await press(() => ui().openWork("board"));
    await press(() => ui().showWorkItem({ kind: "task", project: "p", id: "3" }));
    await press(() => ui().showWorkItem(null));
    expect(b.list()).toBe("/?view=overview [/?view=work&tab=board] /?view=work&tab=board&project=p&task=3");
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openWork(undefined, { kind: "task", project: "p", id: "3" }));
    await press(() => ui().showWorkItem(null));
    expect(b.list()).toBe("/?view=overview /?view=work&tab=board /?session=oc~a [/?view=work&tab=board]");
  });
});

describe("the usage of one session", () => {
  it("is a screen of its own, closed by looking at all of it again", async () => {
    const b = await begin();
    await press(() => ui().openUsage());
    await press(() => ui().openUsage({ session: "oc~a" }));
    expect(b.list()).toBe("/?view=overview /?view=usage [/?view=usage&of=oc~a]");
    await press(() => ui().openUsage({ session: "oc~b" }));
    expect(b.list()).toBe("/?view=overview /?view=usage /?view=usage&of=oc~a [/?view=usage&of=oc~b]");
    await b.back();
    expect(ui().usageOf.session).toBe("oc~a");
    await press(() => ui().openUsage());
    expect(b.list()).toBe("/?view=overview [/?view=usage] /?view=usage&of=oc~a /?view=usage&of=oc~b");
  });

  it("opened from elsewhere: all of it takes its entry", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openUsage({ session: "oc~a" }));
    await press(() => ui().openUsage());
    expect(b.list()).toBe("/?view=overview /?session=oc~a [/?view=usage]");
  });

  it("is shown also when the session is gone", async () => {
    const b = await begin();
    await press(() => ui().openUsage({ session: "oc~a" }));
    await press(() => ui().openOverview());
    useAppStore.setState(sessionState([session("b")]));
    await b.back();
    expect(ui().usageOf.session).toBe("oc~a");
    expect(useToasts.getState().items).toEqual([]);
  });
});

describe("the settings", () => {
  beforeEach(() => ui().openSession("oc~a"));

  it("on a desktop: all their parts have one entry", async () => {
    const at = await begin();
    await press(() => ui().openSettings());
    await press(() => ui().openSettings("notify"));
    await press(() => ui().openSettings("app"));
    expect(at.list()).toBe("/?session=oc~a [/?view=settings&part=app]");
    await press(goBack);
    expect(at.list()).toBe("[/?session=oc~a] /?view=settings&part=app");
    expect(ui().mainView).toBe("session");
    await at.forward();
    expect(ui()).toMatchObject({ mainView: "settings", settingsPart: "app" });
    expect(at.mistakes).toEqual([]);
  });

  it("on a phone: a part is opened from the list of them", async () => {
    const at = await begin("/", [], { phone: true });
    await press(() => ui().openProjectSettings("p"));
    await press(() => ui().openProjectSettings("p", "paths"));
    expect(at.list()).toBe("/?session=oc~a /?view=project&project=p [/?view=project&project=p&part=paths]");
    await at.back();
    expect(ui()).toMatchObject({ mainView: "project", projectShown: { id: "p", part: "" } });
    // The button that leads to the list goes back as well, and does not add another list.
    await press(() => ui().openProjectSettings("p", "access"));
    await press(() => ui().openProjectSettings("p"));
    expect(at.list()).toBe("/?session=oc~a [/?view=project&project=p] /?view=project&project=p&part=access");
    await press(goBack);
    expect(ui().mainView).toBe("session");
    expect(at.mistakes).toEqual([]);
  });

  it("on a phone: a part that a card opened leads back to the card, and its list does too", async () => {
    const at = await begin("/", [], { phone: true });
    await press(() => ui().openProjectSettings("p", "access"));
    await at.back();
    expect(ui().mainView).toBe("session");
    await press(() => ui().openProjectSettings("p", "access"));
    await press(() => ui().openProjectSettings("p"));
    expect(at.list()).toBe("/?session=oc~a [/?view=project&project=p]");
    await press(goBack);
    expect(at.list()).toBe("[/?session=oc~a] /?view=project&project=p");
    expect(at.mistakes).toEqual([]);
  });

  it("of another Project are another screen", async () => {
    useAppStore.setState({ projects: [project, { ...project, id: "q" }] });
    const at = await begin();
    await press(() => ui().openProjectSettings("p", "basic"));
    await press(() => ui().openProjectSettings("q", "basic"));
    await at.back();
    expect(ui().projectShown).toEqual({ id: "p", part: "basic" });
  });

  it("keep their screen when the window gets narrow, and wide again", async () => {
    const at = await begin();
    await press(() => ui().openSettings());
    at.phone = true;
    await press(() => ui().openSettings("github"));
    await at.back();
    expect(ui()).toMatchObject({ mainView: "settings", settingsPart: "" });
    at.phone = false;
    await press(() => ui().openSettings("app"));
    await at.back();
    expect(ui().mainView).toBe("session");
    expect(at.mistakes).toEqual([]);
  });
});

describe("a button that goes back", () => {
  it("leads to where its screen was opened from", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openProviders("oc"));
    await press(goBack);
    expect(ui().mainView).toBe("session");
    expect(b.list()).toBe("/?view=overview [/?session=oc~a] /?view=providers&provider=oc");
  });

  it("leads to 전체 프로젝트 when the page was opened there", async () => {
    ui().openProviders();
    const b = await begin("/?view=providers");
    await press(goBack);
    expect(b.list()).toBe("/?view=providers [/?view=overview]");
  });

  it("leads to 전체 프로젝트 while the browser cannot say", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openSession("oc~b"));
    b.stuck = true;
    // Its tab was closed: the browser is asked to go back.
    await press(() => ui().closeTab("oc~b"));
    goBack();
    expect(ui().mainView).toBe("overview");
    stop();
    ui().openProviders();
    goBack();
    expect(ui().mainView).toBe("overview");
    expect(b.moves).toBe(1);
  });
});

describe("whether what shows was gone back to", () => {
  it("is so for the screen that the browser's button led to, and not for one that is opened from there", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openUsage());
    expect(cameBack()).toBe(false);
    // A screen asks while it is drawn.
    const asked: boolean[] = [];
    const end = useUI.subscribe(() => asked.push(cameBack()));
    await b.back(2);
    end();
    expect(ui().mainView).toBe("overview");
    expect(new Set(asked)).toEqual(new Set([true]));
    ui().openUsage();
    expect(cameBack()).toBe(false);
    await settled();
    await press(() => ui().openOverview());
    expect(cameBack()).toBe(false);
    await b.back();
    expect(cameBack()).toBe(true);
    await b.forward();
    expect(ui().mainView).toBe("overview");
    expect(cameBack()).toBe(true);
  });

  it("is so after a button that goes back", async () => {
    await begin();
    await press(() => ui().openSchedules());
    await press(() => ui().openProviders("oc"));
    await press(goBack);
    expect(ui().mainView).toBe("schedules");
    expect(cameBack()).toBe(true);
  });

  it("is not so for what shows instead of something that is gone", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openUsage());
    useAppStore.setState(sessionState([session("b")]));
    await b.back();
    expect(ui().mainView).toBe("overview");
    expect(cameBack()).toBe(false);
  });
});

describe("on a phone, what covers the screen", () => {
  it("closes before the screen is left", async () => {
    const b = await begin("/", [], { phone: true });
    await press(() => ui().openSession("oc~a"));
    await press(() => void cover());
    expect(b.list()).toBe("/?view=overview /?session=oc~a [/?session=oc~a]");
    await b.back();
    expect(openCovers()).toHaveLength(0);
    expect(ui().mainView).toBe("session");
    await b.back();
    expect(ui().mainView).toBe("overview");
  });

  it("closes one after the other, the topmost first", async () => {
    const b = await begin("/", [], { phone: true });
    const sheet = cover();
    await settled();
    await press(() => void cover());
    await b.back();
    expect(openCovers()).toEqual([sheet]);
    await b.back();
    expect(openCovers()).toHaveLength(0);
    expect(b.list()).toBe("[/?view=overview] /?view=overview /?view=overview");
  });

  it("goes with its screen, when that is closed", async () => {
    const b = await begin("/", [], { phone: true });
    await press(() => ui().openSession("oc~a"));
    cover();
    await settled();
    await press(() => ui().closeTab("oc~a"));
    expect(b.list()).toBe("/?view=overview [/?view=overview]");
    expect(openCovers()).toHaveLength(1);
  });

  it("has no entry any more when it was closed by hand, several with one step", async () => {
    const b = await begin("/", [], { phone: true });
    await press(() => ui().openSession("oc~a"));
    const sheet = cover();
    await settled();
    const dialog = cover();
    await settled();
    expect(b.list()).toBe("/?view=overview /?session=oc~a /?session=oc~a [/?session=oc~a]");
    await press(() => {
      dialog.gone();
      sheet.gone();
    });
    expect(b.list()).toBe("/?view=overview [/?session=oc~a] /?session=oc~a /?session=oc~a");
    expect(b.moves).toBe(1);
    await b.forward();
    expect(b.list()).toBe("/?view=overview [/?session=oc~a] /?session=oc~a /?session=oc~a");
  });

  it("gives its entry to the screen that is opened from it", async () => {
    const b = await begin("/", [], { phone: true });
    const drawer = cover();
    await settled();
    await press(() => {
      drawer.gone();
      ui().openSession("oc~a");
    });
    expect(b.list()).toBe("/?view=overview [/?session=oc~a]");
    const sheet = cover();
    await settled();
    const dialog = cover();
    await settled();
    await press(() => {
      dialog.gone();
      sheet.gone();
      ui().openSession("oc~b");
    });
    expect(b.list()).toBe("/?view=overview /?session=oc~a [/?session=oc~b] /?session=oc~a");
    await b.back();
    expect(ui().layout.left.active).toBe("oc~a");
  });

  it("stays over the next screen, with an entry there", async () => {
    const b = await begin("/", [], { phone: true });
    cover();
    await settled();
    await press(() => ui().openSession("oc~a"));
    expect(b.list()).toBe("/?view=overview /?session=oc~a [/?session=oc~a]");
    await b.back();
    expect(openCovers()).toHaveLength(0);
    expect(ui().mainView).toBe("session");
  });

  it("gets no entry when nobody pressed anything", async () => {
    const b = await begin("/", [], { phone: true });
    b.pressed = false;
    await press(() => ui().openSession("oc~a"));
    await press(() => void cover());
    expect(b.list()).toBe("/?view=overview [/?session=oc~a]");
    await b.back();
    expect(openCovers()).toHaveLength(0);
    expect(ui().mainView).toBe("overview");
  });

  it("asks first, and the next step back takes only the question away", async () => {
    const b = await begin("/", [], { phone: true });
    await press(() => ui().openSchedules());
    let question: ReturnType<typeof cover> | undefined;
    const dialog = cover(() => (question = cover()));
    await settled();
    const { writes } = b;
    b.pressed = false;
    await b.back();
    expect(openCovers()).toEqual([dialog, question]);
    await b.back();
    expect(openCovers()).toEqual([dialog]);
    expect(b.list()).toBe("/?view=overview /?view=schedules [/?view=schedules]");
    expect(b.writes).toBe(writes);
    await b.back();
    expect(openCovers()).toHaveLength(2);
    // Answered: both close.
    await press(() => {
      openCovers()[1].close();
      dialog.gone();
    });
    expect(b.list()).toBe("/?view=overview [/?view=schedules] /?view=schedules");
  });
});

describe("on a phone, a question that going back brought up", () => {
  it("has no entry, also right after a press", async () => {
    const b = await begin("/", [], { phone: true });
    await press(() => ui().openSchedules());
    cover(() => void cover());
    await settled();
    await b.back();
    expect(openCovers()).toHaveLength(2);
    expect(b.list()).toBe("/?view=overview /?view=schedules [/?view=schedules]");
  });
});

describe("on a desktop, what covers the screen", () => {
  it("has no entry, and closes when the screen is left", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => void cover());
    expect(b.list()).toBe("/?view=overview [/?session=oc~a]");
    await b.back();
    expect(openCovers()).toHaveLength(0);
    expect(ui().mainView).toBe("overview");
  });

  it("keeps its screen when it asks first", async () => {
    const b = await begin();
    await press(() => ui().openSchedules());
    const dialog = cover(() => void cover());
    await b.back();
    expect(openCovers()).toHaveLength(2);
    expect(ui().mainView).toBe("schedules");
    expect(b.list()).toBe("/?view=overview [/?view=schedules]");
    await b.back();
    expect(openCovers()).toEqual([dialog]);
    expect(b.list()).toBe("/?view=overview [/?view=schedules]");
  });
});

describe("a page that was loaded", () => {
  it("shows its screen on the entry it was opened with", async () => {
    ui().openSession("oc~b");
    const b = await begin("/?session=oc~b");
    expect(b.list()).toBe("[/?session=oc~b]");
    await press(() => ui().openOverview());
    await b.back();
    expect(ui().layout.left.active).toBe("oc~b");
    await b.forward();
    expect(ui().mainView).toBe("overview");
  });

  it("goes back over the entry of a drawer that is closed now", async () => {
    let b = await begin("/", [], { phone: true });
    await press(() => ui().openSession("oc~a"));
    await press(() => void cover());
    stop();
    (openCovers() as Cover[]).length = 0;
    const were = b.entries();
    const last = were.pop()!;
    b = await begin(last.href, were, { phone: true });
    // The new page finds the state of the entry as it was.
    expect(b.list()).toBe("/?view=overview /?session=oc~a [/?session=oc~a]");
  });

  it("another screen than the address names takes the entry", async () => {
    const b = await begin("/?session=oc~gone");
    expect(b.list()).toBe("[/?view=overview]");
  });
});

describe("the browser", () => {
  it("refuses to write: the next change catches up", async () => {
    const b = await begin();
    b.refuse = true;
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openSession("oc~b"));
    expect(b.list()).toBe("[/?view=overview]");
    b.refuse = false;
    await press(() => ui().openUsage());
    expect(b.list()).toBe("/?view=overview [/?view=usage]");
  });

  it("has the address at once where a reload follows, and nothing more to write later", async () => {
    const b = await begin();
    ui().openDiagnostics();
    expect(b.list()).toBe("[/?view=overview]");
    settleAddress();
    expect(b.list()).toBe("/?view=overview [/?view=diagnostics]");
    const { writes } = b;
    await settled();
    expect(b.writes).toBe(writes);
    stop();
    ui().openUsage();
    settleAddress();
    expect(b.list()).toBe("/?view=overview [/?view=diagnostics]");
  });

  it("does not go: after a while the entry counts as the first one", async () => {
    const b = await begin("/", [], { phone: true });
    await press(() => ui().openSession("oc~a"));
    const sheet = cover();
    await settled();
    b.stuck = true;
    await press(() => sheet.gone());
    await press(() => ui().openUsage());
    // Nothing is written as long as it may still go.
    expect(b.list()).toBe("/?view=overview /?session=oc~a [/?session=oc~a]");
    await vi.advanceTimersByTimeAsync(8_000);
    expect(b.list()).toBe("/?view=overview /?session=oc~a [/?session=oc~a]");
    await vi.advanceTimersByTimeAsync(3_000);
    expect(b.list()).toBe("/?view=overview /?session=oc~a /?session=oc~a [/?view=usage]");
  });

  it("goes without a word: it is seen, and heard of later nothing comes of it", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    b.silent = true;
    await press(() => ui().closeTab("oc~a"));
    await press(() => ui().openUsage());
    expect(b.list()).toBe("[/?view=overview] /?session=oc~a");
    await vi.advanceTimersByTimeAsync(1_000);
    expect(b.list()).toBe("/?view=overview [/?view=usage]");
    ui().openDiagnostics();
    b.popstate();
    await settled();
    expect(ui().mainView).toBe("diagnostics");
    expect(b.list()).toBe("/?view=overview /?view=usage [/?view=diagnostics]");
  });

  it("a # typed after the address is an entry like the others", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await b.hash();
    expect(b.list()).toBe("/?view=overview /?session=oc~a [/?session=oc~a]");
    await b.back(2);
    expect(ui().mainView).toBe("overview");
  });
});

describe("an address whose thing is gone", () => {
  const title = () => useToasts.getState().items.map((t) => t.title);

  it("shows 전체 프로젝트 and says so", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openDraftSession("p", "w2"));
    await press(() => ui().openUsage());
    useAppStore.setState({ projects: [] });
    await b.back();
    expect(ui().mainView).toBe("overview");
    expect(title()).toEqual(["프로젝트를 찾을 수 없습니다"]);
    expect(b.list()).toBe("/?view=overview /?session=oc~a [/?view=overview] /?view=usage");
    useAppStore.setState(sessionState([session("b")]));
    await b.back();
    expect(title()).toEqual(["프로젝트를 찾을 수 없습니다", "세션을 찾을 수 없습니다"]);
    expect(b.list()).toBe("/?view=overview [/?view=overview] /?view=overview /?view=usage");
  });

  it("a task of a Project that is not registered any more", async () => {
    const b = await begin();
    await press(() => ui().openWork("board", { kind: "task", project: "p", id: "3" }));
    await press(() => ui().openUsage());
    useAppStore.setState({ projects: [] });
    await b.back();
    expect(ui().mainView).toBe("overview");
    expect(title()).toEqual(["프로젝트를 찾을 수 없습니다"]);
  });

  it("the usage of Projects: that of those which are left", async () => {
    const b = await begin();
    await press(() => ui().openUsage({ projects: ["p", "q"] }));
    await press(() => ui().openOverview());
    await b.back();
    expect(ui().usageOf.projects).toEqual(["p"]);
    expect(title()).toEqual([]);
    await b.forward();
    useAppStore.setState({ projects: [] });
    await b.back();
    expect(ui().mainView).toBe("overview");
    expect(title()).toEqual(["프로젝트를 찾을 수 없습니다"]);
  });

  it("the settings of a Project that is not registered any more", async () => {
    const b = await begin();
    await press(() => ui().openProjectSettings("p", "access"));
    await press(() => ui().openUsage());
    useAppStore.setState({ projects: [] });
    await b.back();
    expect(ui().mainView).toBe("overview");
    expect(title()).toEqual(["프로젝트를 찾을 수 없습니다"]);
  });

  it("a Provider: the others", async () => {
    const b = await begin();
    await press(() => ui().openProviders("oc"));
    await press(() => ui().openOverview());
    useAppStore.setState({ providers: [] });
    await b.back();
    expect(ui()).toMatchObject({ mainView: "providers", providerShown: { id: "" } });
    expect(title()).toEqual(["Provider를 찾을 수 없습니다"]);
  });

  it("a folder of a new session that is gone: the screen without it", async () => {
    const b = await begin();
    await press(() => ui().openDraftSession("p", "w2"));
    await press(() => ui().openUsage());
    useAppStore.setState({ projects: [{ ...project, workspaces: project.workspaces.slice(0, 1) }] });
    await b.back();
    expect(ui()).toMatchObject({ mainView: "draft", draftProjectId: "p", draftWorkspaceId: "" });
    expect(title()).toEqual([]);
    expect(b.list()).toBe("/?view=overview [/?view=new&project=p] /?view=usage");
  });

  it("a session whose Provider has listed nothing yet is waited for", async () => {
    const b = await begin();
    await press(() => ui().openSession("oc~a"));
    await press(() => ui().openOverview());
    useAppStore.setState(sessionState([]));
    await b.back();
    expect(ui().mainView).toBe("session");
    expect(title()).toEqual([]);
  });
});
