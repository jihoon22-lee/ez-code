// The app's settings. Each part says whether it holds for this browser or for
// all that are connected.
import { EXTERNAL_EDITOR_OPTIONS } from "../../lib/external-editor";
import { GITHUB_HOSTS } from "../../lib/github-host";
import type { LocalePreference } from "../../lib/i18n";
import { PANE_TERMS } from "../../lib/pane-terms";
import { SETTINGS_PARTS, type SettingsPart } from "../../lib/settings-parts";
import { shortcutLabel } from "../../lib/shortcuts";
import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUIGuide } from "../../store/ui-guide";
import { useUI, type ThemeMode } from "../../store/ui-store";
import { Button, Input, Kbd } from "../../ui/primitives";
import { ConnectedBrowsers } from "./ConnectedBrowsers";
import { GitHubServers } from "./GitHubServers";
import { PushSection } from "./PushSection";
import { QrPairSection } from "./QrPairSection";
import { Choices, Group, LinkRow, Row, SettingsFrame, SwitchRow, UnreadRow } from "./SettingsFrame";
import { UpdateSection } from "./UpdateSection";

export function AppSettings() {
  const { t } = useT();
  const shown = useUI((s) => s.settingsPart);
  const open = useUI((s) => s.openSettings);
  const github = useAppStore((s) => s.features.includes(GITHUB_HOSTS));
  const parts = SETTINGS_PARTS.filter((id) => github || id !== "github")
    .map((id) => ({ id, title: t(`settings.part.${id}`), about: t(`settings.part.${id}.about`) }));
  return (
    <SettingsFrame name="settings" title={t("settings.title")} parts={parts} shown={shown} onShow={open}>
      {(part) => <Part part={part} />}
    </SettingsFrame>
  );
}

function Part({ part }: { part: SettingsPart }) {
  const { t } = useT();
  switch (part) {
    case "display":
      return <Display />;
    case "notify":
      return (
        <>
          <BrowserNotifications />
          <PushSection />
        </>
      );
    case "agents":
      return <Agents />;
    case "github":
      return <GitHubServers />;
    case "browsers":
      return (
        <>
          <QrPairSection />
          <ConnectedBrowsers />
        </>
      );
    case "app":
      return (
        <>
          <UpdateSection />
          <Group>
            <LinkRow title={t("settings.diagnostics.title")} detail={t("settings.diagnostics.detail")} onOpen={() => useUI.getState().openDiagnostics()} />
          </Group>
        </>
      );
  }
}

const THEMES = ["system", "dark", "light", "highContrast"] as const;
const themeOf = (id: (typeof THEMES)[number]): ThemeMode => (id === "highContrast" ? "high-contrast" : id);
const LOCALES: readonly LocalePreference[] = ["auto", "ko", "en"];

function Display() {
  const { t } = useT();
  const theme = useUI((s) => s.theme);
  const setTheme = useUI((s) => s.setTheme);
  const locale = useUI((s) => s.locale);
  const setLocale = useUI((s) => s.setLocale);
  const reducedMotion = useUI((s) => s.reducedMotion);
  const setReducedMotion = useUI((s) => s.setReducedMotion);
  const browser = t("settings.holds.browser");
  return (
    <>
      <Group title={t("settings.look")} holds={browser}>
        <Row title={t("settings.language.title")} detail={t("settings.language.hint")}>
          <Choices
            label={t("settings.language.title")}
            value={locale}
            options={LOCALES.map((id) => ({ id, label: t(`settings.language.${id}`) }))}
            onChoose={setLocale}
          />
        </Row>
        <Row title={t("settings.theme.title")}>
          <Choices
            label={t("settings.theme.title")}
            value={theme}
            options={THEMES.map((id) => ({ id: themeOf(id), label: t(`settings.theme.${id}`) }))}
            onChoose={setTheme}
          />
        </Row>
        <SwitchRow checked={reducedMotion} onChange={setReducedMotion} label={t("settings.perf.cpuLabel")} description={t("settings.perf.cpuDesc")} />
      </Group>
      <ExternalEditor holds={browser} />
      <Shortcuts />
    </>
  );
}

function ExternalEditor({ holds }: { holds: string }) {
  const { t } = useT();
  const editor = useUI((s) => s.externalEditor);
  const setEditor = useUI((s) => s.setExternalEditor);
  const template = useUI((s) => s.externalEditorTemplate);
  const setTemplate = useUI((s) => s.setExternalEditorTemplate);
  return (
    <Group title={t("settings.externalEditor.title")} holds={holds}>
      <Row detail={t("settings.externalEditor.detail")}>
        <Choices label={t("settings.externalEditor.title")} value={editor} options={EXTERNAL_EDITOR_OPTIONS} onChoose={setEditor} />
      </Row>
      {editor === "custom" && (
        <Row>
          <div className="min-w-0 flex-1 space-y-1">
            <Input
              size="32"
              aria-label="사용자 지정 외부 에디터 URI 템플릿"
              value={template}
              onChange={(e) => setTemplate(e.target.value)}
              placeholder="예: subl://open?url=file://{path}&line={line}"
              spellCheck={false}
              className="font-mono"
            />
            <p className="text-12 text-dim">
              사용 가능한 자리 표시자: <code>{"{path}"}</code>, <code>{"{line}"}</code>, <code>{"{col}"}</code>
            </p>
          </div>
        </Row>
      )}
    </Group>
  );
}

const SHORTCUTS = [
  ["명령 팔레트 열기", "K"],
  [PANE_TERMS.toggleLeftSidebar, "B"],
  [PANE_TERMS.toggleRightTools, "J"],
  [PANE_TERMS.toggleSplit, "\\"],
  ["대화 내 검색", "F"],
  ["편집 중인 파일 저장", "S"],
] as const;

function Shortcuts() {
  const { t } = useT();
  return (
    <Group
      title={t("settings.shortcuts.title")}
      action={<Button size="24" className="touch-hit" onClick={() => useUI.getState().setShortcutsOpen(true)}>{t("settings.shortcuts.all")}</Button>}
    >
      <dl className="divide-y divide-border">
        {SHORTCUTS.map(([label, key]) => (
          <div key={key} className="flex items-center justify-between gap-3 px-3.5 py-2 text-13">
            <dt className="text-text">{label}</dt>
            <dd><Kbd>{shortcutLabel(key)}</Kbd></dd>
          </div>
        ))}
      </dl>
    </Group>
  );
}

function BrowserNotifications() {
  const { t } = useT();
  const on = useUI((s) => s.desktopNotifications);
  const setOn = useUI((s) => s.setDesktopNotifications);

  async function turnOn() {
    if (typeof window === "undefined" || !("Notification" in window)) {
      return toast("이 브라우저는 데스크톱 알림을 지원하지 않습니다", "error");
    }
    if (Notification.permission === "denied") {
      return toast("브라우저에서 알림 권한이 차단되어 있습니다", "error");
    }
    const permission = Notification.permission === "granted" ? "granted" : await Notification.requestPermission().catch(() => "denied");
    setOn(permission === "granted");
    if (permission === "granted") toast("브라우저 알림을 켰습니다", "success");
    else toast("알림 권한이 허용되지 않았습니다", "info");
  }

  return (
    <Group title={t("settings.notify.title")} holds={t("settings.holds.browser")}>
      <SwitchRow
        checked={on}
        onChange={(next) => (next ? void turnOn() : setOn(false))}
        label={t("settings.notify.label")}
        description={t("settings.notify.desc")}
      />
    </Group>
  );
}

function Agents() {
  const { t } = useT();
  const guide = useUIGuide();
  const ui = useUI.getState;
  return (
    <>
      <Group>
        <LinkRow title={t("settings.providers.title")} detail={t("settings.providers.detail")} onOpen={() => ui().openProviders()} />
        <LinkRow title={t("settings.presets.title")} detail={t("settings.presets.detail")} onOpen={() => ui().setPresetsDialog({})} />
        <LinkRow title={t("settings.snippets.title")} detail={t("settings.snippets.detail")} onOpen={() => ui().setSnippetsOpen(true)} />
      </Group>
      <Group title={t("settings.richUI.title")} holds={t("settings.holds.all")}>
        <SwitchRow
          checked={guide.enabled}
          disabled={!guide.ready || guide.busy}
          onChange={(next) => void guide.set(next)}
          label={t("settings.richUI.label")}
          description={`${t("settings.richUI.desc")} ${t(guide.supported ? "settings.richUI.until" : "settings.richUI.unsupported")}`}
        />
        {guide.failed && <UnreadRow text={t("settings.richUI.unread")} busy={guide.busy} onRetry={guide.retry} />}
      </Group>
    </>
  );
}
