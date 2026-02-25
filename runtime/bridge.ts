type JSONValue = string | number | boolean | null | JSONValue[] | { [key: string]: JSONValue };

/** Runtime handle for Deno APIs used by this bridge (avoids relying on global Deno types in the IDE). */
const deno = (globalThis as unknown as {
  Deno: {
    args: string[];
    stdin: { readable: ReadableStream<Uint8Array> };
    stdout: { write(p: Uint8Array): Promise<number> };
    exit(code?: number): never;
  };
}).Deno;

type JSONRPCRequest = {
  jsonrpc: "2.0";
  id: string;
  method: string;
  params?: JSONValue;
};

type JSONRPCResponse = {
  jsonrpc: "2.0";
  id: string;
  result?: JSONValue;
  error?: {
    code: number;
    message: string;
    data?: JSONValue;
  };
};

type FetchRequestPayload = {
  method: string;
  url: string;
  headers?: Record<string, string[]>;
  body_base64?: string;
  env?: Record<string, string>;
};

type FetchResponsePayload = {
  status: number;
  headers: Record<string, string[]>;
  body_base64?: string;
};

type WorkerHandler = (request: Request, env: Record<string, string>, ctx: {
  waitUntil: (promise: Promise<unknown>) => void;
  passThroughOnException: () => void;
}) => Promise<Response> | Response;

function parseWorkerPath(args: string[]): string {
  const workerIndex = args.indexOf("--worker");
  if (workerIndex === -1 || !args[workerIndex + 1]) {
    throw new Error("missing required --worker <path> argument");
  }
  const path = args[workerIndex + 1];
  if (path.startsWith("file://")) {
    return path;
  }
  if (path.startsWith("/")) {
    return `file://${path}`;
  }
  throw new Error(`worker path must be absolute, got: ${path}`);
}

function fromBase64(encoded?: string): Uint8Array | undefined {
  if (!encoded) {
    return undefined;
  }
  const binary = atob(encoded);
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) {
    out[i] = binary.charCodeAt(i);
  }
  return out;
}

function toBase64(bytes: Uint8Array): string {
  if (bytes.length === 0) {
    return "";
  }
  let binary = "";
  const chunkSize = 0x8000;
  for (let i = 0; i < bytes.length; i += chunkSize) {
    const chunk = bytes.subarray(i, i + chunkSize);
    binary += String.fromCharCode(...chunk);
  }
  return btoa(binary);
}

function collectResponseHeaders(headers: Headers): Record<string, string[]> {
  const out: Record<string, string[]> = {};
  for (const [key, value] of headers.entries()) {
    if (!out[key]) {
      out[key] = [];
    }
    out[key].push(value);
  }
  return out;
}

function toRequestHeaders(raw?: Record<string, string[]>): Headers {
  const headers = new Headers();
  if (!raw) {
    return headers;
  }
  for (const [key, values] of Object.entries(raw)) {
    for (const value of values) {
      headers.append(key, value);
    }
  }
  return headers;
}

async function sendResponse(response: JSONRPCResponse): Promise<void> {
  const encoder = new TextEncoder();
  const line = JSON.stringify(response) + "\n";
  await deno.stdout.write(encoder.encode(line));
}

function parseLines(buffer: string): { lines: string[]; remainder: string } {
  const lines: string[] = [];
  let start = 0;
  while (true) {
    const index = buffer.indexOf("\n", start);
    if (index === -1) {
      return { lines, remainder: buffer.slice(start) };
    }
    lines.push(buffer.slice(start, index));
    start = index + 1;
  }
}

async function main() {
  const workerPath = parseWorkerPath(deno.args);
  const imported = await import(workerPath);

  const handler: WorkerHandler | undefined = imported?.default?.fetch ?? imported?.fetch;
  if (!handler) {
    throw new Error("worker module must export default.fetch or fetch");
  }

  const decoder = new TextDecoder();
  const reader = deno.stdin.readable.getReader();
  let partial = "";

  while (true) {
    const { value, done } = await reader.read();
    if (done) {
      break;
    }

    partial += decoder.decode(value, { stream: true });
    const parsed = parseLines(partial);
    partial = parsed.remainder;

    for (const rawLine of parsed.lines) {
      const line = rawLine.trim();
      if (!line) {
        continue;
      }

      let request: JSONRPCRequest;
      try {
        request = JSON.parse(line) as JSONRPCRequest;
      } catch (error) {
        await sendResponse({
          jsonrpc: "2.0",
          id: "unknown",
          error: {
            code: -32700,
            message: "parse error",
            data: { message: String(error) },
          },
        });
        continue;
      }

      if (request.method !== "runtime.fetch") {
        await sendResponse({
          jsonrpc: "2.0",
          id: request.id,
          error: {
            code: -32601,
            message: `method not found: ${request.method}`,
          },
        });
        continue;
      }

      try {
        const params = (request.params ?? {}) as FetchRequestPayload;
        const body = fromBase64(params.body_base64);
        const requestInit: RequestInit = {
          method: params.method,
          headers: toRequestHeaders(params.headers),
        };

        if (body && params.method !== "GET" && params.method !== "HEAD") {
          requestInit.body = body.slice();
        }

        const incomingRequest = new Request(params.url, requestInit);
        const context = {
          waitUntil: (_promise: Promise<unknown>) => {
            // No-op in MVP runtime.
          },
          passThroughOnException: () => {
            // No-op in MVP runtime.
          },
        };

        const workerResponse = await handler(incomingRequest, params.env ?? {}, context);
        const responseBody = new Uint8Array(await workerResponse.arrayBuffer());
        const payload: FetchResponsePayload = {
          status: workerResponse.status,
          headers: collectResponseHeaders(workerResponse.headers),
          body_base64: toBase64(responseBody),
        };

        await sendResponse({
          jsonrpc: "2.0",
          id: request.id,
          result: payload,
        });
      } catch (error) {
        const err = error as Error;
        await sendResponse({
          jsonrpc: "2.0",
          id: request.id,
          error: {
            code: -32000,
            message: err?.message ?? "worker execution failed",
            data: {
              name: err?.name ?? "Error",
              message: err?.message ?? "unknown error",
              stack: err?.stack ?? "",
            },
          },
        });
      }
    }
  }
}

main().catch(async (error) => {
  const err = error as Error;
  await sendResponse({
    jsonrpc: "2.0",
    id: "bootstrap",
    error: {
      code: -32001,
      message: err?.message ?? "bridge bootstrap failed",
      data: {
        stack: err?.stack ?? "",
      },
    },
  });
  deno.exit(1);
});
