// Managed by ez-code Native Surface integration.
import { checkProjectScope } from "./transport.mjs";

const actions = new Set(["shell", "external_directory", "read", "edit"]);

export default {
  id: "ez-code-project-scope",
  async setup(host) {
    // An unavailable registration must not show up as an active plugin.
    await host.permission.hook("evaluate", async (event) => {
      // Never change an ask or deny from OpenCode or another plugin.
      if (!actions.has(event.action) || event.effect !== "allow") return;
      const result = await checkProjectScope({
        directory: host.location.directory,
        session: event.sessionID,
        action: event.action,
        resources: event.resources,
      });
      if (result === "pass") return;
      event.effect = "ask";
      event.message = result === "ask" ? "ez-code:project-scope-v2" : "ez-code:scope-unavailable";
    });
  },
};
