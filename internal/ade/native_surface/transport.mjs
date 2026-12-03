// Managed by ez-code Native Surface integration.
import { request } from "node:http";

const requestLimit = 60 * 1024;
const responseLimit = 16 * 1024;

async function callNativeBroker(path, unavailable, origin, document, signal) {
  const socketPath = process.env.EZ_NATIVE_TOOL_SOCKET;
  const secret = process.env.EZ_NATIVE_TOOL_SECRET;
  if (!socketPath || !secret || !origin.session || !origin.message || signal?.aborted) {
    return unavailable;
  }
  const payload = Buffer.from(JSON.stringify({ ...origin, document }));
  if (payload.length > requestLimit) return unavailable;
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
        if (response.statusCode !== 200) {
          response.destroy();
          resolve(unavailable);
          return;
        }
        const chunks = [];
        let total = 0;
        response.on("data", (chunk) => {
          total += chunk.length;
          if (total > responseLimit) {
            response.destroy();
            resolve(unavailable);
            return;
          }
          chunks.push(chunk);
        });
        response.on("error", reject);
        response.on("aborted", () => reject(new Error("aborted")));
        response.on("end", () => {
          try {
            const result = JSON.parse(Buffer.concat(chunks).toString("utf8"));
            resolve(typeof result.text === "string" ? result.text : unavailable);
          } catch {
            resolve(unavailable);
          }
        });
      });
      call.on("error", reject);
      call.setTimeout(10 * 60 * 1000, () => call.destroy());
      call.end(payload);
    });
  } catch {
    return unavailable;
  }
}

export const callSurfaceBroker = (...args) =>
  callNativeBroker("/native/surfaces", "The app could not display the structured response.", ...args);
export const callReviewBroker = (...args) =>
  callNativeBroker("/native/review", "Scoped workspace review is unavailable.", ...args);
export const callDelegationBroker = (...args) =>
  callNativeBroker("/native/delegate", "The app did not confirm a delegated task.", ...args);
