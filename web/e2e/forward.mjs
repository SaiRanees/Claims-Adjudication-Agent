// Plumbing for the browser test in Playwright's container, where localhost is the container,
// not the host. While the tests run, this carries localhost:5173 to the web service and
// localhost:8333 to SeaweedFS byte for byte, so the browser loads the page from its real origin
// and PUTs to the upload URL exactly as signed (S3_PUBLIC_ENDPOINT), as it would on the host.
// Nothing is rewritten: the Host and Origin headers and the CORS preflight are the browser's own.
import net from "node:net";

const routes = [
  { port: 5173, host: "web" },
  { port: 8333, host: "seaweedfs" },
];

export default async function forward() {
  const servers = await Promise.all(
    routes.map(
      ({ port, host }) =>
        new Promise((resolve, reject) => {
          const server = net.createServer((client) => {
            const upstream = net.connect(port, host);
            client.pipe(upstream).pipe(client);
            client.on("error", () => upstream.destroy());
            upstream.on("error", () => client.destroy());
          });
          server.once("error", reject);
          server.listen({ port, host: "::", ipv6Only: false }, () => resolve(server));
        }),
    ),
  );
  return async () => {
    await Promise.all(servers.map((s) => new Promise((resolve) => s.close(resolve))));
  };
}
