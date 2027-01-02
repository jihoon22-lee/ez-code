// The title of the page. A screen reader says it first, and the browser's
// history, a bookmark and the list of windows have nothing else. It names the
// screen and nothing that is on it: a history may be shared between devices, as
// the address is (route.ts).
import { resolveLocale, translate, type LocalePreference } from "../lib/i18n";
import { SCREEN_NAME } from "../lib/screen-names";
import type { Route } from "./route";

let view: Route["view"] | undefined;
let waiting = 0;
let locale: LocalePreference = "auto";

const nameOf = (of: Route["view"]): string => {
  const t = (key: Parameters<typeof translate>[1]) => translate(resolveLocale(locale), key);
  switch (of) {
    case "overview":
      return t("overview.title");
    case "new":
      return t("nav.newSession");
    case "settings":
      return t("settings.title");
    case "project":
      return t("project.settings");
    default:
      return SCREEN_NAME[of];
  }
};

/**
 * Names the screen the address leads to. navigation.ts says it once the address
 * is written: the browser gives a new title to the entry it is on.
 */
export function titleScreen(shown: Route["view"]) {
  if (view === shown) return;
  view = shown;
  write();
}

/** How many requests wait for an answer, and the language. */
export function titleWaiting(count: number, language: LocalePreference) {
  waiting = count;
  locale = language;
  write();
}

function write() {
  document.title = `${waiting > 0 ? `(${waiting}) ` : ""}${view ? `${nameOf(view)} · ` : ""}ez-code`;
}
