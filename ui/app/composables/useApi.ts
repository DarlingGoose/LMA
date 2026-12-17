import { computed } from "vue";

export interface SSEParsedEvent {
  event: string;
  data: string;
}

export function extractApiError(err: unknown): {
  code?: string;
  message: string;
} {
  if (err && typeof err === "object") {
    const anyErr = err as {
      data?: {
        error?: string | { code?: string; message?: string };
        message?: string;
        code?: string;
      };
      response?: {
        _data?: {
          error?: string | { code?: string; message?: string };
          message?: string;
          code?: string;
        };
      };
      statusMessage?: string;
      message?: string;
    };
    const data = anyErr.data ?? anyErr.response?._data;
    if (data) {
      if (data.error && typeof data.error === "object") {
        if (data.error.message) {
          return { code: data.error.code, message: data.error.message };
        }
      }
      if (typeof data.error === "string" && data.error.trim()) {
        return { code: data.code, message: data.error.trim() };
      }
      if (typeof data.message === "string" && data.message.trim()) {
        return { code: data.code, message: data.message.trim() };
      }
    }
    if (anyErr.message) return { message: anyErr.message };
  }
  return { message: String(err) };
}

export function useApi() {
  const config = useRuntimeConfig();
  const apiBase = computed(() =>
    (config.public.apiBase || "").replace(/\/$/, ""),
  );

  function resolveUrl(path: string): string {
    if (path.startsWith("http://") || path.startsWith("https://")) {
      return path;
    }
    const normalized = path.startsWith("/") ? path : `/${path}`;
    return `${apiBase.value}${normalized}`;
  }

  async function request<T>(
    path: string,
    options?: {
      method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
      body?: Record<string, unknown> | unknown[];
      query?: Record<string, string | number | boolean | undefined>;
      headers?: Record<string, string>;
      signal?: AbortSignal;
      retry?: number | false;
      keepalive?: boolean;
    },
  ): Promise<T> {
    const ssrHeaders = import.meta.server ? useRequestHeaders(["cookie"]) : {};
    return await $fetch<T>(resolveUrl(path), {
      method: options?.method ?? "GET",
      body: options?.body,
      query: options?.query,
      credentials: "include",
      signal: options?.signal,
      retry: options?.retry,
      keepalive: options?.keepalive,
      headers: {
        ...ssrHeaders,
        ...(options?.headers ?? {}),
      },
    });
  }

  async function streamSSE(
    path: string,
    body: Record<string, unknown>,
    onEvent: (ev: SSEParsedEvent) => void,
    signal?: AbortSignal,
  ): Promise<void> {
    const resp = await fetch(resolveUrl(path), {
      method: "POST",
      credentials: "include",
      headers: {
        "Content-Type": "application/json",
        Accept: "text/event-stream",
      },
      body: JSON.stringify(body),
      signal,
    });

    if (!resp.ok) {
      const errText = await resp.text().catch(() => resp.statusText);
      throw new Error(errText || `Request failed (${resp.status})`);
    }

    if (!resp.body) {
      throw new Error("Response body is empty");
    }

    const reader = resp.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";
    let currentEvent = "message";
    let dataLines: string[] = [];

    const flush = () => {
      if (dataLines.length > 0) {
        onEvent({
          event: currentEvent || "message",
          data: dataLines.join("\n"),
        });
      }
      currentEvent = "message";
      dataLines = [];
    };

    const processLine = (line: string) => {
      if (line === "") {
        flush();
      } else if (line.startsWith("event:")) {
        currentEvent = line.slice(6).trim();
      } else if (line.startsWith("data:")) {
        dataLines.push(line.slice(5).trimStart());
      }
    };

    while (true) {
      const { value, done } = await reader.read();
      if (done) {
        buffer += decoder.decode();
        if (buffer) processLine(buffer.replace(/\r$/, ""));
        flush();
        break;
      }
      buffer += decoder.decode(value, { stream: true });
      const lines = buffer.split(/\r?\n/);
      buffer = lines.pop() ?? "";

      for (const line of lines) {
        processLine(line);
      }
    }
  }

  return {
    apiBase,
    resolveUrl,
    request,
    streamSSE,
  };
}
