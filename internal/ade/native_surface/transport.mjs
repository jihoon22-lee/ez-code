// Managed by ez-code Native Surface integration.
import { request } from "node:http";

const requestLimit = 60 * 1024;
const scopeLimit = 240 * 1024; // the parts of a command and all of it
const responseLimit = 16 * 1024;
const reasonLimit = 240;

async function callNativeBroker(path, unavailable, origin, document, signal) {
  const socketPath = process.env.EZ_NATIVE_TOOL_SOCKET;
  const secret = process.env.EZ_NATIVE_TOOL_SECRET;
  const scope = path === "/native/project-scope";
  if (!socketPath || !secret || !origin.session || (!origin.message && !scope) || signal?.aborted) {
    return unavailable;
  }
  const payload = Buffer.from(JSON.stringify({ ...origin, document }));
  const longest = scope ? scopeLimit : requestLimit;
  if (payload.length > longest) return `${unavailable} (it is longer than ${longest} bytes)`;
  try {
    return await new Promise((resolve, reject) => {
      const call = request({
        socketPath,
        method: "POST",
        path,
        signal,
        agent: false,
        headers: {
          "Authorization": "Bearer " + secret,
          "Content-Type": "application/json",
          "Content-Length": String(payload.length),
        },
      }, (response) => {
        const chunks = [];
        let total = 0;
        const limit = response.statusCode === 200 ? responseLimit : reasonLimit;
        response.on("data", (chunk) => {
          total += chunk.length;
          if (total > limit) {
            response.destroy();
            resolve(unavailable);
            return;
          }
          chunks.push(chunk);
        });
        response.on("error", reject);
        response.on("aborted", () => reject(new Error("aborted")));
        response.on("end", () => {
          const body = Buffer.concat(chunks).toString("utf8");
          if (response.statusCode !== 200) {
            // The broker says in one line why it refused (a read-only
            // review, a limit, an expired form), so the agent need not retry
            // something that cannot succeed.
            const reason = body.trim();
            resolve(reason && !/[\u0000-\u001f\u007f]/.test(reason) ? `${unavailable} (${reason})` : unavailable);
            return;
          }
          try {
            const result = JSON.parse(body);
            resolve(typeof result.text === "string" ? result.text : unavailable);
          } catch {
            resolve(unavailable);
          }
        });
      });
      call.on("error", reject);
      // Idle socket timeout. The Daemon keeps a form for 30 minutes
      // (surfaceFormLifetime); stay connected a little longer than that.
      call.setTimeout(31 * 60 * 1000, () => call.destroy());
      call.end(payload);
    });
  } catch {
    return unavailable;
  }
}

export const callSurfaceBroker = (...args) =>
  callNativeBroker("/native/surfaces", "The app could not display the structured response.", ...args);

export const callSurfaceRemove = (...args) =>
  callNativeBroker("/native/surfaces/remove", "The app could not remove the surface.", ...args);

export const callProjectTool = (origin, signal) =>
  callNativeBroker("/native/tools", "The app could not run this tool.", origin, undefined, signal);

// What a Daemon before v0.15.0 says to a request with a field it does not know.
const unknownField = "unavailable (요청 형식을 확인하세요.)";

// The Daemon can be rolled back while OpenCode still runs this file. It is asked
// the way it knows then, about the parts of the command alone.
export const checkProjectScope = async (origin, call) => {
  const signal = AbortSignal.timeout(4000);
  const ask = (request) => callNativeBroker("/native/project-scope", "unavailable", request, undefined, signal);
  const result = await ask({ ...origin, ...call });
  return result === unknownField ? ask(origin) : result;
};
