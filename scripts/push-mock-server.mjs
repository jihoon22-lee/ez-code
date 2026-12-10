#!/usr/bin/env node
// A mock Web Push service for the real-process push checks. Node standard
// library only; it listens on 127.0.0.1 and never reaches anything else.
//
//   node scripts/push-mock-server.mjs --state-dir DIR
//     Listens on 127.0.0.1 on a free port. Once it accepts requests it writes
//     DIR/server.json {"origin","port","pid"} (a temporary file renamed into
//     place) and appends every push it records to DIR/received.jsonl. It ends
//     on SIGTERM or SIGINT, and when the process that started it ends.
//   node scripts/push-mock-server.mjs --self-test
//     RFC 8291 Appendix A, VAPID checks and an HTTP round trip on a private
//     loopback port. Exit status 0 when every check passed.
//
// Routes (JSON):
//   POST /control/devices        a browser subscription: a P-256 key pair and
//                                16 auth bytes -> {"id","endpoint","keys":{"p256dh","auth"}}
//   POST /push/<id>              the push resource. The request is checked as
//                                RFC 8030/8291/8292 require (Content-Encoding
//                                aes128gcm, an integer TTL, Authorization
//                                "vapid t=<JWT>, k=<key>" with an ES256 token
//                                for this origin that expires within 24 hours,
//                                a mailto:/https: sub if any), decrypted and
//                                recorded. 201 when it passes, 400 with the
//                                reason recorded when not, 404 for an unknown id.
//   POST /control/next           {"device","status","retryAfter"?,"count"?:1}
//                                the next `count` pushes to the device that
//                                pass the checks are recorded and answered
//                                with `status` (and Retry-After when given).
//                                A push that fails a check is answered 400 and
//                                leaves the armed answers for the next ones.
//   GET  /control/received[?device=<id>]
//                                the device's records in arrival order, or
//                                every device's when no id is given.
//
// A record: {"seq","at","device","headers":{ttl,urgency,topic,contentEncoding,
// contentType},"vapid":{aud,exp,sub,k,valid},"payload","size","status","error"?}.

import {
  createCipheriv,
  createDecipheriv,
  createECDH,
  createHash,
  createHmac,
  createPublicKey,
  generateKeyPairSync,
  randomBytes,
  sign,
  verify,
} from "node:crypto";
import { appendFileSync, mkdirSync, renameSync, writeFileSync } from "node:fs";
import { createServer, request as httpRequest } from "node:http";
import { join } from "node:path";

const HOST = "127.0.0.1";
const MAX_MESSAGE = 4096; // RFC 8030 7.2: what a push service must accept, header included.
const MAX_BODY = 64 * 1024;
const DAY = 86400;
const URGENCY = new Set(["very-low", "low", "normal", "high"]);
const B64URL = /^[A-Za-z0-9_-]*$/;

// A request that does not meet the RFCs. The message is the recorded reason.
class Check extends Error {}

const hmac = (key, data) => createHmac("sha256", key).update(data).digest();
const text = (value) => Buffer.from(value, "utf8");

function unb64(value, what) {
  if (typeof value !== "string" || !B64URL.test(value) || value.length % 4 === 1) {
    throw new Check(`${what} is not base64url`);
  }
  const raw = Buffer.from(value, "base64url");
  if (raw.toString("base64url") !== value) throw new Check(`${what} is not canonical base64url`);
  return raw;
}

// RFC 8291 3.3-3.4 and RFC 8188 2.2-2.3, record 0 (its nonce is NONCE itself).
function deriveKeys({ ecdhSecret, auth, uaPublic, asPublic, salt }) {
  const prkKey = hmac(auth, ecdhSecret);
  const keyInfo = Buffer.concat([text("WebPush: info\0"), uaPublic, asPublic]);
  const ikm = hmac(prkKey, Buffer.concat([keyInfo, Buffer.from([1])]));
  const prk = hmac(salt, ikm);
  const cek = hmac(prk, Buffer.concat([text("Content-Encoding: aes128gcm\0"), Buffer.from([1])])).subarray(0, 16);
  const nonce = hmac(prk, Buffer.concat([text("Content-Encoding: nonce\0"), Buffer.from([1])])).subarray(0, 12);
  return { prkKey, keyInfo, ikm, prk, cek, nonce };
}

// header (salt 16 | rs uint32 | idlen 1 | keyid = the sender's public key) || one record.
function decryptMessage(body, { ua, uaPublic, auth }) {
  if (body.length < 21) throw new Check("the body is shorter than the aes128gcm header");
  const salt = body.subarray(0, 16);
  const rs = body.readUInt32BE(16);
  const idlen = body[20];
  if (idlen !== 65) throw new Check(`the key id is ${idlen} bytes, not a 65-byte P-256 public key`);
  if (body.length < 21 + idlen + 17) throw new Check("the body holds no complete record");
  const asPublic = body.subarray(21, 21 + idlen);
  if (asPublic[0] !== 4) throw new Check("the key id is not an uncompressed P-256 point");
  const ciphertext = body.subarray(21 + idlen);
  if (rs < 18) throw new Check(`record size ${rs} is below 18`);
  if (ciphertext.length > rs) {
    throw new Check(`the ciphertext (${ciphertext.length} bytes) is more than one record of ${rs} bytes`);
  }
  let ecdhSecret;
  try {
    ecdhSecret = ua.computeSecret(asPublic);
  } catch {
    throw new Check("the key id is not a point on P-256");
  }
  const keys = deriveKeys({ ecdhSecret, auth, uaPublic, asPublic, salt });
  const decipher = createDecipheriv("aes-128-gcm", keys.cek, keys.nonce);
  decipher.setAuthTag(ciphertext.subarray(ciphertext.length - 16));
  let padded;
  try {
    padded = Buffer.concat([decipher.update(ciphertext.subarray(0, ciphertext.length - 16)), decipher.final()]);
  } catch {
    throw new Check("AES-128-GCM authentication failed: wrong keys or a changed message");
  }
  // RFC 8188 2: the last record ends with 0x02 and any number of zeros.
  let end = padded.length - 1;
  while (end >= 0 && padded[end] === 0) end--;
  if (end < 0) throw new Check("the record has no padding delimiter");
  if (padded[end] !== 2) {
    throw new Check(`the padding delimiter is 0x${padded[end].toString(16).padStart(2, "0")}, not 0x02 of the last record`);
  }
  return { plaintext: padded.subarray(0, end), salt, rs, asPublic, ecdhSecret, ...keys };
}

// The application server's side, for the self-test only.
function encryptMessage(plaintext, { uaPublic, auth, as, salt, rs = 4096, delimiter = 2, padding = 0 }) {
  const asPublic = as.getPublicKey();
  const ecdhSecret = as.computeSecret(uaPublic);
  const keys = deriveKeys({ ecdhSecret, auth, uaPublic, asPublic, salt });
  const cipher = createCipheriv("aes-128-gcm", keys.cek, keys.nonce);
  const record = Buffer.concat([plaintext, Buffer.from([delimiter]), Buffer.alloc(padding)]);
  const sealed = Buffer.concat([cipher.update(record), cipher.final(), cipher.getAuthTag()]);
  const header = Buffer.alloc(21);
  salt.copy(header, 0);
  header.writeUInt32BE(rs, 16);
  header[20] = asPublic.length;
  return { message: Buffer.concat([header, asPublic, sealed]), ecdhSecret, ...keys };
}

function validSub(sub) {
  if (typeof sub !== "string") return false;
  if (sub.startsWith("mailto:")) return /^mailto:[^@\s]+@[^@\s]+$/.test(sub);
  if (!sub.startsWith("https:")) return false;
  try {
    const url = new URL(sub);
    return url.protocol === "https:" && url.host !== "";
  } catch {
    return false;
  }
}

// RFC 8292: "vapid t=<JWT>, k=<key>". Fills `vapid` as far as it gets, so a
// rejected request still shows what it carried.
function checkVapid(authorization, origin, nowMs, vapid) {
  const scheme = /^vapid\s+(.+)$/i.exec(authorization ?? "");
  if (!scheme) throw new Check("Authorization is not the vapid scheme");
  const params = {};
  for (const part of scheme[1].split(",")) {
    const pair = /^\s*([A-Za-z]+)\s*=\s*([^\s,]+)\s*$/.exec(part);
    if (!pair) throw new Check("the vapid Authorization parameters are malformed");
    const name = pair[1].toLowerCase();
    if (name in params) throw new Check(`the vapid Authorization repeats ${name}`);
    params[name] = pair[2];
  }
  if (!params.t || !params.k) throw new Check("the vapid Authorization lacks t or k");
  vapid.k = params.k;
  const parts = params.t.split(".");
  if (parts.length !== 3) throw new Check("the JWT does not have three parts");
  let header, claims;
  try {
    header = JSON.parse(unb64(parts[0], "the JWT header").toString("utf8"));
    claims = JSON.parse(unb64(parts[1], "the JWT claims").toString("utf8"));
  } catch (error) {
    throw error instanceof Check ? error : new Check("the JWT header or claims are not JSON");
  }
  if (claims === null || typeof claims !== "object" || Array.isArray(claims)) throw new Check("the JWT claims are not an object");
  vapid.aud = claims.aud ?? null;
  vapid.exp = claims.exp ?? null;
  vapid.sub = claims.sub ?? null;
  const names = header && typeof header === "object" ? Object.keys(header).sort().join(",") : "";
  if (names !== "alg,typ" || header.typ !== "JWT" || header.alg !== "ES256") {
    throw new Check(`the JWT header ${JSON.stringify(header)} is not {"typ":"JWT","alg":"ES256"}`);
  }
  const key = unb64(params.k, "k");
  if (key.length !== 65 || key[0] !== 4) throw new Check("k is not a 65-byte uncompressed P-256 public key");
  let publicKey;
  try {
    publicKey = createPublicKey({
      key: { kty: "EC", crv: "P-256", x: key.subarray(1, 33).toString("base64url"), y: key.subarray(33).toString("base64url") },
      format: "jwk",
    });
  } catch {
    throw new Check("k is not a point on P-256");
  }
  const signature = unb64(parts[2], "the JWT signature");
  if (signature.length !== 64) throw new Check(`the ES256 signature is ${signature.length} bytes, not 64 (raw r || s)`);
  const signed = Buffer.from(`${parts[0]}.${parts[1]}`, "ascii");
  if (!verify("sha256", signed, { key: publicKey, dsaEncoding: "ieee-p1363" }, signature)) {
    throw new Check("the JWT signature does not verify with k");
  }
  if (claims.aud !== origin) throw new Check(`aud ${JSON.stringify(claims.aud)} is not this push service's origin ${origin}`);
  if (!Number.isInteger(claims.exp)) throw new Check("exp is not an integer");
  const now = Math.floor(nowMs / 1000);
  if (claims.exp <= now) throw new Check("exp is not in the future");
  if (claims.exp > now + DAY) throw new Check("exp is more than 24 hours ahead");
  if ("sub" in claims && !validSub(claims.sub)) throw new Check(`sub ${JSON.stringify(claims.sub)} is not a mailto: or https: URI`);
  vapid.valid = true;
}

function newDevice(number) {
  const ua = createECDH("prime256v1");
  ua.generateKeys();
  return {
    number,
    id: randomBytes(16).toString("base64url"),
    ua,
    uaPublic: ua.getPublicKey(),
    auth: randomBytes(16),
    records: [],
    next: [],
  };
}

function inspectPush(device, request, body, origin) {
  const now = Date.now();
  const headers = request.headers;
  const errors = [];
  const ttlText = headers.ttl;
  const seen = {
    ttl: ttlText === undefined ? null : /^\d+$/.test(ttlText) ? Number(ttlText) : ttlText,
    urgency: headers.urgency ?? null,
    topic: headers.topic ?? null,
    contentEncoding: headers["content-encoding"] ?? null,
    contentType: headers["content-type"] ?? null,
  };
  if (seen.contentEncoding !== "aes128gcm") errors.push(`Content-Encoding ${JSON.stringify(seen.contentEncoding)} is not aes128gcm`);
  if (ttlText === undefined) errors.push("TTL is missing");
  else if (!Number.isSafeInteger(seen.ttl)) errors.push(`TTL ${JSON.stringify(ttlText)} is not an integer`);
  if (seen.urgency !== null && !URGENCY.has(seen.urgency)) errors.push(`Urgency ${JSON.stringify(seen.urgency)} is not an RFC 8030 value`);
  if (seen.topic !== null && !/^[A-Za-z0-9_-]{1,32}$/.test(seen.topic)) errors.push("Topic is not at most 32 base64url characters");
  const vapid = { aud: null, exp: null, sub: null, k: null, valid: false };
  try {
    checkVapid(headers.authorization, origin, now, vapid);
  } catch (error) {
    if (!(error instanceof Check)) throw error;
    errors.push(error.message);
  }
  let payload = null;
  if (body.length > MAX_MESSAGE) errors.push(`the body is ${body.length} bytes, more than ${MAX_MESSAGE}`);
  try {
    const opened = decryptMessage(body, { ua: device.ua, uaPublic: device.uaPublic, auth: device.auth });
    if (vapid.k !== null && opened.asPublic.toString("base64url") === vapid.k) {
      errors.push("the VAPID signing key was also used for the key exchange (RFC 8292 3.2)");
    }
    let parsed;
    try {
      parsed = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(opened.plaintext));
    } catch {
      throw new Check("the decrypted payload is not UTF-8 JSON");
    }
    if (parsed === null || typeof parsed !== "object" || Array.isArray(parsed)) throw new Check("the decrypted payload is not a JSON object");
    payload = parsed;
  } catch (error) {
    if (!(error instanceof Check)) throw error;
    errors.push(error.message);
  }
  return { at: now, headers: seen, vapid, payload, size: body.length, errors };
}

function sendJSON(response, status, value, extra = {}) {
  const data = Buffer.from(JSON.stringify(value));
  response.writeHead(status, { "content-type": "application/json", "content-length": data.length, ...extra });
  response.end(data);
}

async function readBody(request) {
  const chunks = [];
  let size = 0;
  for await (const chunk of request) {
    size += chunk.length;
    if (size > MAX_BODY) return null;
    chunks.push(chunk);
  }
  return Buffer.concat(chunks);
}

function readJSON(body) {
  if (body.length === 0) return {};
  const value = JSON.parse(body.toString("utf8"));
  if (value === null || typeof value !== "object" || Array.isArray(value)) throw new SyntaxError("not an object");
  return value;
}

// Start the service; stateDir null keeps nothing on disk (the self-test).
function startServer({ stateDir = null, log = () => {} } = {}) {
  const devices = new Map();
  const state = { origin: "", seq: 0 };

  function record(device, seen, status, error) {
    const entry = {
      seq: ++state.seq,
      at: seen.at,
      device: device.id,
      headers: seen.headers,
      vapid: seen.vapid,
      payload: seen.payload,
      size: seen.size,
      status,
    };
    if (error) entry.error = error;
    device.records.push(entry);
    if (stateDir) appendFileSync(join(stateDir, "received.jsonl"), JSON.stringify(entry) + "\n", { mode: 0o600 });
    const what = entry.payload ? `${entry.payload.kind}/${entry.payload.tag}` : "-";
    log(`push ${entry.seq} device #${device.number} -> ${status} ${what}${error ? ` (${error})` : ""}`);
  }

  async function handle(request, response) {
    const url = new URL(request.url, state.origin);
    const body = await readBody(request);
    if (body === null) return sendJSON(response, 413, { error: "request body too large" });
    const push = /^\/push\/([A-Za-z0-9_-]+)$/.exec(url.pathname);
    if (push) {
      const device = devices.get(push[1]);
      if (!device) return sendJSON(response, 404, { error: "no such subscription" });
      if (request.method !== "POST") return sendJSON(response, 405, { error: "POST a push message" });
      const seen = inspectPush(device, request, body, state.origin);
      if (seen.errors.length) {
        const error = seen.errors.join("; ");
        record(device, seen, 400, error);
        return sendJSON(response, 400, { error });
      }
      const armed = device.next.shift();
      if (!armed) {
        record(device, seen, 201);
        response.writeHead(201, { location: `${state.origin}/message/${randomBytes(8).toString("hex")}`, "content-length": 0 });
        return response.end();
      }
      record(device, seen, armed.status);
      // The answer names the subscription, as real services often do: none
      // of it may reach ez-code's own records.
      const extra = armed.retryAfter === null ? {} : { "retry-after": String(armed.retryAfter) };
      return sendJSON(response, armed.status, { error: `mock answer ${armed.status} for ${state.origin}/push/${device.id}` }, extra);
    }
    if (url.pathname === "/control/devices" && request.method === "POST") {
      const device = newDevice(devices.size + 1);
      devices.set(device.id, device);
      return sendJSON(response, 200, {
        id: device.id,
        endpoint: `${state.origin}/push/${device.id}`,
        keys: { p256dh: device.uaPublic.toString("base64url"), auth: device.auth.toString("base64url") },
      });
    }
    if (url.pathname === "/control/next" && request.method === "POST") {
      let input;
      try {
        input = readJSON(body);
      } catch {
        return sendJSON(response, 400, { error: "send a JSON object" });
      }
      const device = devices.get(input.device);
      if (!device) return sendJSON(response, 404, { error: "no such device" });
      const count = input.count ?? 1;
      const retryAfter = input.retryAfter ?? null;
      if (!Number.isInteger(input.status) || input.status < 200 || input.status > 599) {
        return sendJSON(response, 400, { error: "status must be an integer from 200 to 599" });
      }
      if (!Number.isInteger(count) || count < 1 || count > 100) return sendJSON(response, 400, { error: "count must be 1-100" });
      if (retryAfter !== null && !(Number.isInteger(retryAfter) && retryAfter >= 0)) {
        return sendJSON(response, 400, { error: "retryAfter must be a whole number of seconds" });
      }
      for (let i = 0; i < count; i++) device.next.push({ status: input.status, retryAfter });
      response.writeHead(204);
      return response.end();
    }
    if (url.pathname === "/control/received" && request.method === "GET") {
      const id = url.searchParams.get("device");
      if (id === null) {
        const all = [...devices.values()].flatMap((device) => device.records).sort((a, b) => a.seq - b.seq);
        return sendJSON(response, 200, all);
      }
      const device = devices.get(id);
      if (!device) return sendJSON(response, 404, { error: "no such device" });
      return sendJSON(response, 200, device.records);
    }
    return sendJSON(response, 404, { error: "no such route" });
  }

  const server = createServer((request, response) => {
    handle(request, response).catch((error) => {
      log(`error: ${error.stack || error}`);
      if (!response.headersSent) sendJSON(response, 500, { error: "mock push service error" });
      else response.destroy();
    });
  });
  return new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, HOST, () => {
      const { port } = server.address();
      state.origin = `http://${HOST}:${port}`;
      resolve({ server, port, origin: state.origin, devices });
    });
  });
}

async function serve(stateDir) {
  mkdirSync(stateDir, { recursive: true, mode: 0o700 });
  const { server, port, origin } = await startServer({ stateDir, log: (line) => console.log(line) });
  const parent = process.ppid;
  let ending = false;
  const end = (why) => {
    if (ending) return;
    ending = true;
    console.log(`ending: ${why}`);
    server.close(() => process.exit(0));
    server.closeAllConnections();
    setTimeout(() => process.exit(0), 2000).unref();
  };
  process.on("SIGTERM", () => end("SIGTERM"));
  process.on("SIGINT", () => end("SIGINT"));
  // A harness killed outright cannot stop this process; its end is noticed here.
  setInterval(() => {
    if (process.ppid !== parent) end("the parent process ended");
  }, 1000).unref();
  const target = join(stateDir, "server.json");
  const temporary = join(stateDir, `.server.json.${process.pid}`);
  writeFileSync(temporary, JSON.stringify({ origin, port, pid: process.pid }) + "\n", { mode: 0o600 });
  renameSync(temporary, target);
  console.log(`listening on ${origin}`);
}

// ---------------------------------------------------------------------------
// Self-test.

// RFC 8291 Appendix A, base64url as printed there (line breaks removed).
const RFC8291 = {
  plaintext: "V2hlbiBJIGdyb3cgdXAsIEkgd2FudCB0byBiZSBhIHdhdGVybWVsb24",
  asPublic: "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8",
  asPrivate: "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw",
  uaPublic: "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4",
  uaPrivate: "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94",
  salt: "DGv6ra1nlYgDCS1FRnbzlw",
  auth: "BTBZMqHH6r4Tts7J_aSIgg",
  ecdhSecret: "kyrL1jIIOHEzg3sM2ZWRHDRB62YACZhhSlknJ672kSs",
  prkKey: "Snr3JMxaHVDXHWJn5wdC52WjpCtd2EIEGBykDcZW32k",
  ikm: "S4lYMb_L0FxCeq0WhDx813KgSYqU26kOyzWUdsXYyrg",
  prk: "09_eUZGrsvxChDCGRCdkLiDXrReGOEVeSCdCcPBSJSc",
  cekInfo: "Q29udGVudC1FbmNvZGluZzogYWVzMTI4Z2NtAA",
  cek: "oIhVW04MRdy2XN9CiKLxTg",
  nonceInfo: "Q29udGVudC1FbmNvZGluZzogbm9uY2UA",
  nonce: "4h_95klXJ5E_qnoN",
  header: "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8",
  padded: "V2hlbiBJIGdyb3cgdXAsIEkgd2FudCB0byBiZSBhIHdhdGVybWVsb24C",
  ciphertext: "8pfeW0KbunFT06SuDKoJH9Ql87S1QUrdirN6GcG7sFz1y1sqLgVi1VhjVkHsUoEsbI_0LpXMuGvnzQ",
};

function vapidKey() {
  const { privateKey, publicKey } = generateKeyPairSync("ec", { namedCurve: "P-256" });
  const jwk = publicKey.export({ format: "jwk" });
  const raw = Buffer.concat([Buffer.from([4]), Buffer.from(jwk.x, "base64url"), Buffer.from(jwk.y, "base64url")]);
  return { privateKey, raw };
}

function vapidToken(key, claims, header = { typ: "JWT", alg: "ES256" }) {
  const input = `${text(JSON.stringify(header)).toString("base64url")}.${text(JSON.stringify(claims)).toString("base64url")}`;
  const signature = sign("sha256", Buffer.from(input), { key: key.privateKey, dsaEncoding: "ieee-p1363" });
  return `${input}.${signature.toString("base64url")}`;
}

const authorization = (token, key) => `vapid t=${token}, k=${key.raw.toString("base64url")}`;

function call(port, method, path, { headers = {}, body = null } = {}) {
  return new Promise((resolve, reject) => {
    const data = body === null ? null : Buffer.isBuffer(body) ? body : text(JSON.stringify(body));
    const request = httpRequest(
      { host: HOST, port, method, path, headers: { ...headers, ...(data ? { "content-length": data.length } : {}) } },
      (response) => {
        const chunks = [];
        response.on("data", (chunk) => chunks.push(chunk));
        response.on("end", () => {
          const raw = Buffer.concat(chunks);
          let json = null;
          try {
            json = raw.length ? JSON.parse(raw.toString("utf8")) : null;
          } catch {}
          resolve({ status: response.statusCode, headers: response.headers, json });
        });
      },
    );
    request.on("error", reject);
    request.end(data ?? undefined);
  });
}

async function selfTest() {
  let checks = 0;
  const check = (condition, what) => {
    if (!condition) throw new Error(`self-test failed: ${what}`);
    checks++;
  };
  const same = (actual, expected, what) =>
    check(Buffer.isBuffer(expected) ? Buffer.isBuffer(actual) && actual.equals(expected) : actual === expected, what);
  const rejects = (run, pattern, what) => {
    try {
      run();
    } catch (error) {
      check(error instanceof Check && pattern.test(error.message), `${what} (got: ${error.message})`);
      return;
    }
    check(false, `${what} was accepted`);
  };
  const v = Object.fromEntries(Object.entries(RFC8291).map(([name, value]) => [name, Buffer.from(value, "base64url")]));

  // 1. RFC 8291 Appendix A, every intermediate on the way in.
  const ua = createECDH("prime256v1");
  ua.setPrivateKey(v.uaPrivate);
  same(ua.getPublicKey(), v.uaPublic, "ua_private gives ua_public");
  const as = createECDH("prime256v1");
  as.setPrivateKey(v.asPrivate);
  same(as.getPublicKey(), v.asPublic, "as_private gives as_public");
  same(text("Content-Encoding: aes128gcm\0"), v.cekInfo, "cek_info");
  same(text("Content-Encoding: nonce\0"), v.nonceInfo, "nonce_info");
  const header = Buffer.alloc(21);
  v.salt.copy(header, 0);
  header.writeUInt32BE(4096, 16);
  header[20] = 65;
  same(Buffer.concat([header, v.asPublic]), v.header, "header = salt || rs 4096 || idlen 65 || as_public");
  same(Buffer.concat([v.plaintext, Buffer.from([2])]), v.padded, "padded plaintext = plaintext || 0x02");
  const message = Buffer.concat([v.header, v.ciphertext]);
  same(message.length, 86 + 58, "the Appendix A message is 144 bytes");
  const opened = decryptMessage(message, { ua, uaPublic: v.uaPublic, auth: v.auth });
  same(opened.salt, v.salt, "salt read from the header");
  same(opened.rs, 4096, "record size read from the header");
  same(opened.asPublic, v.asPublic, "key id read from the header");
  same(opened.ecdhSecret, v.ecdhSecret, "ecdh_secret");
  same(opened.prkKey, v.prkKey, "PRK_key");
  same(opened.keyInfo, Buffer.concat([text("WebPush: info\0"), v.uaPublic, v.asPublic]), "key_info");
  same(opened.ikm, v.ikm, "IKM");
  same(opened.prk, v.prk, "PRK");
  same(opened.cek, v.cek, "CEK");
  same(opened.nonce, v.nonce, "NONCE");
  same(opened.plaintext, v.plaintext, "plaintext");

  // 2. The sending side with Appendix A's key and salt gives Appendix A's message.
  const sealed = encryptMessage(v.plaintext, { uaPublic: v.uaPublic, auth: v.auth, as, salt: v.salt });
  same(sealed.message, message, "encrypting the Appendix A plaintext gives header || ciphertext byte for byte");

  // 3. A round trip with fresh keys, and what a single last record must look like.
  const device = newDevice(1);
  const sender = () => {
    const key = createECDH("prime256v1");
    key.generateKeys();
    return key;
  };
  const words = text(JSON.stringify({ kind: "test", body: "이 기기로 알림이 도착했습니다." }));
  const seal = (options = {}) =>
    encryptMessage(words, { uaPublic: device.uaPublic, auth: device.auth, as: sender(), salt: randomBytes(16), ...options }).message;
  const open = (body) => decryptMessage(body, { ua: device.ua, uaPublic: device.uaPublic, auth: device.auth });
  same(open(seal()).plaintext, words, "round trip with fresh keys and salt");
  same(open(seal({ padding: 300 })).plaintext, words, "zeros after the 0x02 delimiter are padding");
  rejects(() => open(seal({ delimiter: 1 })), /not 0x02/, "a 0x01 delimiter (not the last record)");
  rejects(() => open(seal({ rs: 40 })), /more than one record/, "a message longer than its record size");
  const otherAuth = encryptMessage(words, { uaPublic: device.uaPublic, auth: randomBytes(16), as: sender(), salt: randomBytes(16) }).message;
  rejects(() => open(otherAuth), /authentication failed/, "a message for another auth secret");
  const changed = Buffer.from(seal());
  changed[changed.length - 20] ^= 1;
  rejects(() => open(changed), /authentication failed/, "a changed ciphertext");
  const shortId = Buffer.from(seal());
  shortId[20] = 64;
  rejects(() => open(shortId), /not a 65-byte/, "a key id of 64 bytes");

  // 4. VAPID with a fresh key.
  const origin = "http://127.0.0.1:9";
  const key = vapidKey();
  const now = Date.now();
  const exp = Math.floor(now / 1000) + 12 * 3600;
  const vapid = () => ({ aud: null, exp: null, sub: null, k: null, valid: false });
  const verifies = (value) => {
    const seen = vapid();
    checkVapid(value, origin, now, seen);
    return seen;
  };
  const good = verifies(authorization(vapidToken(key, { aud: origin, exp }), key));
  check(good.valid && good.aud === origin && good.exp === exp && good.sub === null, "a fresh ES256 token verifies");
  same(good.k, key.raw.toString("base64url"), "k is recorded");
  const contact = verifies(authorization(vapidToken(key, { aud: origin, exp, sub: "mailto:push@example.com" }), key));
  same(contact.sub, "mailto:push@example.com", "a mailto: sub is accepted");
  check(verifies(`VAPID k=${key.raw.toString("base64url")},t=${vapidToken(key, { aud: origin, exp })}`).valid, "parameters in either order");
  const token = vapidToken(key, { aud: origin, exp });
  const [h, c, s] = token.split(".");
  const forged = `${h}.${text(JSON.stringify({ aud: origin, exp: exp + 60 })).toString("base64url")}.${s}`;
  rejects(() => verifies(authorization(forged, key)), /does not verify/, "a JWT whose claims were changed");
  const flipped = Buffer.from(s, "base64url");
  flipped[10] ^= 1;
  rejects(() => verifies(authorization(`${h}.${c}.${flipped.toString("base64url")}`, key)), /does not verify/, "a JWT with a changed signature");
  rejects(() => verifies(authorization(token, vapidKey())), /does not verify/, "a JWT checked with another k");
  rejects(() => verifies(authorization(vapidToken(key, { aud: "https://push.example.net", exp }), key)), /aud/, "a token for another origin");
  rejects(() => verifies(authorization(vapidToken(key, { aud: `${origin}/`, exp }), key)), /aud/, "an aud that is not exactly the origin");
  rejects(() => verifies(authorization(vapidToken(key, { aud: origin, exp: Math.floor(now / 1000) + DAY + 60 }), key)), /24 hours/, "exp more than 24 hours ahead");
  rejects(() => verifies(authorization(vapidToken(key, { aud: origin, exp: Math.floor(now / 1000) - 1 }), key)), /future/, "an expired token");
  rejects(() => verifies(authorization(vapidToken(key, { aud: origin, exp: exp + 0.5 }), key)), /integer/, "a fractional exp");
  rejects(() => verifies(authorization(vapidToken(key, { aud: origin, exp, sub: "push@example.com" }), key)), /sub/, "a sub that is not a URI");
  rejects(() => verifies(authorization(vapidToken(key, { aud: origin, exp, sub: "" }), key)), /sub/, "an empty sub");
  rejects(() => verifies(authorization(vapidToken(key, { aud: origin, exp }, { alg: "ES256" }), key)), /header/, "a JWT header without typ");
  rejects(() => verifies(authorization(vapidToken(key, { aud: origin, exp }, { typ: "JWT", alg: "HS256" }), key)), /header/, "another alg");
  const der = sign("sha256", Buffer.from(`${h}.${c}`), key.privateKey);
  rejects(() => verifies(authorization(`${h}.${c}.${der.toString("base64url")}`, key)), /not 64/, "a DER signature");
  const offCurve = Buffer.concat([Buffer.from([4]), Buffer.alloc(64, 1)]).toString("base64url");
  rejects(() => verifies(`vapid t=${token}, k=${offCurve}`), /k is not/, "a k off the curve");
  rejects(() => verifies(`WebPush ${token}`), /vapid scheme/, "the old WebPush scheme");
  rejects(() => verifies(`vapid t=${token}`), /lacks/, "a vapid header without k");

  // 5. The service over HTTP, as the Daemon reaches it.
  const { server, port, origin: base } = await startServer();
  try {
    const minted = await call(port, "POST", "/control/devices");
    same(minted.status, 200, "POST /control/devices");
    const subscription = minted.json;
    same(subscription.endpoint, `${base}/push/${subscription.id}`, "the endpoint is this origin's push resource");
    same(Buffer.from(subscription.keys.p256dh, "base64url").length, 65, "p256dh is 65 bytes");
    same(Buffer.from(subscription.keys.auth, "base64url").length, 16, "auth is 16 bytes");
    const pushKey = vapidKey();
    const path = `/push/${subscription.id}`;
    const payload = { v: 1, kind: "test", title: "ez-code 알림 시험", body: "이 기기로 알림이 도착했습니다.", tag: "ez-test", session: "", url: "/" };
    const message = (options = {}) => {
      const raw = encryptMessage(text(JSON.stringify(options.payload ?? payload)), {
        uaPublic: Buffer.from(subscription.keys.p256dh, "base64url"),
        auth: Buffer.from(subscription.keys.auth, "base64url"),
        as: sender(),
        salt: randomBytes(16),
      }).message;
      const claims = { aud: options.aud ?? base, exp: Math.floor(Date.now() / 1000) + 12 * 3600 };
      const topic = createHash("sha256").update(payload.tag).digest("base64url").slice(0, 32);
      const headers = {
        "content-encoding": "aes128gcm",
        "content-type": "application/octet-stream",
        ttl: "60",
        urgency: "normal",
        topic,
        authorization: authorization(vapidToken(pushKey, claims), pushKey),
        ...(options.headers ?? {}),
      };
      for (const [name, value] of Object.entries(headers)) if (value === null) delete headers[name];
      return { headers, body: raw };
    };
    const received = async () => (await call(port, "GET", `/control/received?device=${subscription.id}`)).json;
    const arm = (body) => call(port, "POST", "/control/next", { body: { device: subscription.id, ...body } });

    let answer = await call(port, "POST", path, message());
    same(answer.status, 201, "a valid push is answered 201");
    check(answer.headers.location?.startsWith(`${base}/message/`), "201 names the message resource");
    let records = await received();
    same(records.length, 1, "one record");
    const first = records[0];
    check(first.error === undefined && first.status === 201 && first.vapid.valid, "the record is valid");
    same(JSON.stringify(first.payload), JSON.stringify(payload), "the decrypted payload");
    same(first.headers.ttl, 60, "TTL recorded as a number");
    same(first.headers.contentType, "application/octet-stream", "Content-Type recorded");
    same(first.vapid.k, pushKey.raw.toString("base64url"), "k recorded");
    same(first.vapid.aud, base, "aud recorded");

    same((await arm({ status: 429, retryAfter: 1 })).status, 204, "POST /control/next");
    answer = await call(port, "POST", path, message());
    same(answer.status, 429, "an armed 429");
    same(answer.headers["retry-after"], "1", "Retry-After sent with the 429");
    same((await call(port, "POST", path, message())).status, 201, "the next push is accepted again");
    await arm({ status: 500, count: 2 });
    same((await call(port, "POST", path, message())).status, 500, "first of two armed 500s");
    answer = await call(port, "POST", path, message());
    same(answer.status, 500, "second of two armed 500s");
    check(answer.json.error.includes(subscription.id), "an armed answer names the subscription in its body");
    same((await call(port, "POST", path, message())).status, 201, "the arming ran out");
    await arm({ status: 410 });
    answer = await call(port, "POST", path, message({ aud: "https://elsewhere.example" }));
    same(answer.status, 400, "a push that fails a check is answered 400 even when an answer is armed");
    check(/aud/.test(answer.json.error), "the 400 names the reason");
    same((await call(port, "POST", path, message())).status, 410, "the armed 410 waits for a push that passes");
    same((await call(port, "POST", path, message({ headers: { "content-encoding": "aesgcm" } }))).status, 400, "Content-Encoding aesgcm");
    same((await call(port, "POST", path, message({ headers: { ttl: null } }))).status, 400, "no TTL");
    same((await call(port, "POST", path, message({ headers: { ttl: "1.5" } }))).status, 400, "a TTL that is not an integer");
    same((await call(port, "POST", path, message({ headers: { urgency: "urgent" } }))).status, 400, "an unknown Urgency");
    same((await call(port, "POST", path, message({ headers: { topic: "x".repeat(33) } }))).status, 400, "a Topic of 33 characters");
    same((await call(port, "POST", path, message({ headers: { authorization: null } }))).status, 400, "no Authorization");
    const big = message({ payload: { ...payload, body: "가".repeat(1400) } });
    same((await call(port, "POST", path, big)).status, 400, "a message over 4096 bytes");
    const plain = message();
    plain.body = Buffer.from(plain.body);
    plain.body[plain.body.length - 1] ^= 1;
    same((await call(port, "POST", path, plain)).status, 400, "a message that does not decrypt");
    records = await received();
    same(records.length, 16, `every push to a known device is recorded (${records.length})`);
    check(records.filter((r) => r.status === 400).every((r) => typeof r.error === "string" && r.error), "each 400 records its reason");
    check(records.every((r, i) => i === 0 || r.seq > records[i - 1].seq), "records keep arrival order");
    same((await call(port, "POST", "/push/AAAAAAAAAAAAAAAAAAAAAA", message())).status, 404, "an unknown subscription");
    same((await call(port, "GET", path)).status, 405, "GET on a push resource");
    same((await call(port, "GET", "/control/received?device=nope")).status, 404, "records of an unknown device");
    same((await arm({ status: 99 })).status, 400, "an armed status below 200");
    same((await call(port, "POST", "/control/next", { body: { device: "nope", status: 410 } })).status, 404, "arming an unknown device");
    const second = (await call(port, "POST", "/control/devices")).json;
    await call(port, "POST", `/push/${second.id}`, message());
    const all = (await call(port, "GET", "/control/received")).json;
    same(all.length, 17, `every device's records when no device is named (${all.length})`);
    check(all.some((r) => r.device === second.id && r.status === 400), "a push sealed for another device does not decrypt");
  } finally {
    server.closeAllConnections();
    server.close();
  }
  console.log(`push mock self-test passed: ${checks} checks (RFC 8291 Appendix A, VAPID, HTTP)`);
}

async function main() {
  const args = process.argv.slice(2);
  if (args.length === 1 && args[0] === "--self-test") return selfTest();
  let stateDir = null;
  if (args.length === 2 && args[0] === "--state-dir") stateDir = args[1];
  else if (args.length === 1 && args[0].startsWith("--state-dir=")) stateDir = args[0].slice("--state-dir=".length);
  if (!stateDir) {
    console.error("usage: push-mock-server.mjs --state-dir DIR | --self-test");
    process.exit(2);
  }
  await serve(stateDir);
}

main().catch((error) => {
  console.error(error.stack || String(error));
  process.exit(1);
});
