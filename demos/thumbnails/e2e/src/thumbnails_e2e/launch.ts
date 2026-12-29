const { startServer } = await import(process.argv[2]);
const server = startServer({
  port: 0,
  config: { baseUrl: process.argv[3], token: "local-test", channel: "test", folder: "" },
});
console.log(server.port);
for (const signal of ["SIGTERM", "SIGINT", "SIGHUP"]) {
  process.on(signal, () => server.stop(true));
}
