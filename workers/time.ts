export default {
  async fetch(): Promise<Response> {
    const payload = {
      worker: "time",
      now_iso: new Date().toISOString(),
    };

    return new Response(JSON.stringify(payload, null, 2), {
      status: 200,
      headers: {
        "content-type": "application/json",
        "x-edge-worker": "time",
      },
    });
  },
};
