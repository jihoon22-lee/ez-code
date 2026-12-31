// Managed by ez-code Native Surface integration.
import { checkProjectScope } from "./transport.mjs";

const actions = new Set(["shell", "external_directory", "read", "edit"]);
const kept = 128;

export default {
  id: "ez-code-project-scope",
  async setup(host) {
    // OpenCode asks about the parts of a command, without the "cd" between
    // them and without the folder the command starts in. The input of the
    // tool has both. A command can lead to more than one question, so it is
    // kept until newer ones take its place.
    const commands = new Map();
    const nameOf = (event, source) => [event.sessionID, source?.messageID, source?.id].join(" ");

    // An unavailable registration must not show up as an active plugin.
    await host.tool.hook("execute.before", (event) => {
      const input = event.input;
      if (typeof input?.command !== "string") return;
      commands.set(nameOf(event, event), {
        command: input.command,
        workdir: typeof input.workdir === "string" ? input.workdir : undefined,
      });
      if (commands.size > kept) commands.delete(commands.keys().next().value);
    });

    await host.permission.hook("evaluate", async (event) => {
      // Never change an ask or deny from OpenCode or another plugin.
      if (!actions.has(event.action) || event.effect !== "allow") return;
      const result = await checkProjectScope({
        directory: host.location.directory,
        session: event.sessionID,
        action: event.action,
        resources: event.resources,
      }, {
        message: event.source?.messageID,
        call: event.source?.id,
        ...commands.get(nameOf(event, event.source)),
      });
      if (result === "pass") return;
      event.effect = "ask";
      event.message = result === "ask" ? "ez-code:project-scope-v2" : "ez-code:scope-unavailable";
    });
  },
};
