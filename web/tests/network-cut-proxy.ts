import { createServer, request, type IncomingMessage } from "node:http";
import { connect, type Socket } from "node:net";

// An HTTP proxy between a test's browser and the app, with a switch that
// cuts the browser's network: Playwright's offline mode keeps a stream that
// is already open (the app's event stream goes on delivering through it), so
// the cut happens here instead. While cut, every connection the browser has
// open is reset and every new one is refused, as when a laptop drops off its
// network; restoring lets new connections through again.

export interface NetworkCutProxy {
  /** For browser.newContext({ proxy }): loopback is proxied too. */
  proxy: { server: string; bypass: string };
  /** How many requests and tunnels went through it. */
  seen(): number;
  cut(): void;
  restore(): void;
  close(): Promise<void>;
}

export async function startNetworkCutProxy(): Promise<NetworkCutProxy> {
  let down = false;
  let seen = 0;
  const sockets = new Set<Socket>();
  const track = (socket: Socket) => {
    // Keep-alive can deliver the same socket on multiple requests.
    if (sockets.has(socket)) return;
    sockets.add(socket);
    socket.on("close", () => sockets.delete(socket));
    socket.on("error", () => socket.destroy());
  };
  const server = createServer((req: IncomingMessage, res) => {
    seen++;
    const target = new URL(req.url ?? "/");
    const upstream = request(
      { host: target.hostname, port: target.port, path: target.pathname + target.search, method: req.method, headers: req.headers },
      (answer) => {
        res.writeHead(answer.statusCode ?? 502, answer.headers);
        answer.pipe(res);
      },
    );
    upstream.on("socket", track);
    upstream.on("error", () => res.destroy());
    req.pipe(upstream);
  });
  server.on("connection", (socket: Socket) => {
    if (down) socket.destroy();
    else track(socket);
  });
  // WebSockets (the terminal) go through CONNECT.
  server.on("connect", (req: IncomingMessage, client: Socket, head: Buffer) => {
    seen++;
    const [host, port] = (req.url ?? "").split(":");
    const upstream = connect(Number(port), host, () => {
      client.write("HTTP/1.1 200 Connection Established\r\n\r\n");
      upstream.write(head);
      upstream.pipe(client);
      client.pipe(upstream);
    });
    track(upstream);
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address() as { port: number };
  return {
    proxy: { server: `http://127.0.0.1:${port}`, bypass: "<-loopback>" },
    seen: () => seen,
    cut() {
      down = true;
      for (const socket of sockets) socket.destroy();
    },
    restore() {
      down = false;
    },
    close: () =>
      new Promise<void>((resolve) => {
        for (const socket of sockets) socket.destroy();
        server.close(() => resolve());
      }),
  };
}
