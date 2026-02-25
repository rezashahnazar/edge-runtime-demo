export default {
  async fetch(request: Request, env: Record<string, string>): Promise<Response> {
    const url = new URL(request.url);
    const payload = {
      worker: "hello",
      greeting: env.GREETING ?? "Hello",
      method: request.method,
      path: url.pathname,
      query: Object.fromEntries(url.searchParams.entries()),
    };

    return new Response(JSON.stringify(payload, null, 2), {
      status: 200,
      headers: {
        "content-type": "application/json",
        "x-edge-worker": "hello",
      },
    });
  },
};
