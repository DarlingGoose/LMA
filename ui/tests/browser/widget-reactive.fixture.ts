import { createApp, h, nextTick } from "vue";
import WidgetHost from "../../app/components/widgets/WidgetHost.vue";
import WidgetNode from "../../app/components/widgets/WidgetNode.vue";
import { registerWidgetTestComponents } from "./widget-test-components";
const calls: string[] = [];
const aborted: string[] = [];
const observedStates: Array<{ query?: string; region?: string }> = [];
let pageCalls = 0;
const eventURLs: string[] = [];
Object.assign(globalThis, {
  useRuntimeConfig: () => ({ public: { apiBase: "https://api.example.test" } }),
  $fetch: (
    _path: string,
    options: {
      body?: { state?: { query?: string; region?: string } };
      signal?: AbortSignal;
    },
  ) =>
    new Promise((resolve, reject) => {
      if (_path.includes("/artifacts/")) {
        pageCalls++;
        resolve({
          content: '{"items":[{"id":"item-0000"}]}',
          next_offset: 32,
          has_more: true,
        });
        return;
      }
      if (_path.endsWith("/subscriptions")) {
        resolve({
          subscription_id: "live-fixture",
          snapshot: {
            status: "ready",
            data: { value: 1 },
            timestamp: new Date().toISOString(),
          },
        });
        return;
      }
      if (!_path.endsWith("/snapshot")) {
        reject(new Error("Unexpected non-snapshot request"));
        return;
      }
      const query = options.body?.state?.query ?? "";
      calls.push(query);
      observedStates.push({ ...options.body?.state });
      const timer = setTimeout(
        () =>
          resolve({
            status: query ? "ready" : "empty",
            data: query ? { query } : null,
            timestamp: new Date().toISOString(),
            artifact:
              query === "ab"
                ? {
                    id: "00000000-0000-4000-8000-000000000001",
                    total_bytes: 64000,
                    expires_at: new Date(Date.now() + 3600000).toISOString(),
                  }
                : undefined,
          }),
        query === "a" ? 850 : 20,
      );
      options.signal?.addEventListener(
        "abort",
        () => {
          aborted.push(query);
          // Simulate a transport that still resolves after cancellation.
          if (query !== "a") {
            clearTimeout(timer);
            reject(new DOMException("Aborted", "AbortError"));
          }
        },
        { once: true },
      );
    }),
  IntersectionObserver: class {
    callback: IntersectionObserverCallback;
    constructor(callback: IntersectionObserverCallback) {
      this.callback = callback;
    }
    observe(target: Element) {
      this.callback(
        [{ isIntersecting: true, target } as IntersectionObserverEntry],
        this as unknown as IntersectionObserver,
      );
    }
    disconnect() {}
  },
  EventSource: class {
    constructor(url: string) {
      eventURLs.push(url);
    }
    addEventListener() {}
    close() {}
  },
});

const definition = {
  id: "search",
  name: "Search",
  revision: 1,
  state: {
    query: { type: "string", max_length: 80 },
    region: { type: "string", max_length: 8 },
  },
  sources: [
    {
      id: "results",
      tool: "search",
      refresh: "manual",
      when: "$state.query",
      debounce_ms: 300,
      arguments: { query: "$state.query", region: "$state.region" },
    },
  ],
  root: {
    type: "column",
    children: [
      { type: "input", id: "query", label: "Search" },
      { type: "input", id: "region", label: "Region" },
      { type: "text", value: "$sources.results.query" },
    ],
  },
};

registerWidgetTestComponents(
  createApp({
    render: () =>
      h(WidgetHost, {
        connectorId: "fixture",
        pluginId: "fixture",
        definition,
      }),
  }),
)
  .component("WidgetsWidgetNode", WidgetNode)
  .mount("#app");

const live = document.createElement("div");
document.body.append(live);

registerWidgetTestComponents(
  createApp({
    render: () =>
      h(WidgetHost, {
        connectorId: "fixture",
        pluginId: "fixture",
        definition: {
          id: "live",
          name: "Live",
          revision: 1,
          sources: [
            {
              id: "current",
              tool: "current",
              refresh: "polling",
              interval_seconds: 5,
            },
          ],
          root: {
            type: "text",
            value: "$sources.current.value",
          },
        },
      }),
  }),
)
  .component("WidgetsWidgetNode", WidgetNode)
  .mount(live);

const saved = document.createElement("div");
saved.id = "saved";
document.body.append(saved);

registerWidgetTestComponents(
  createApp({
    render: () =>
      h(WidgetHost, {
        connectorId: "fixture",
        pluginId: "fixture",
        definition,
        mode: "snapshot",
        snapshot: {
          results: {
            data: { query: "saved" },
            timestamp: new Date().toISOString(),
          },
        },
      }),
  }),
)
  .component("WidgetsWidgetNode", WidgetNode)
  .mount(saved);

setTimeout(() => {
  const input = document.querySelector<HTMLInputElement>("#app input")!;

  input.value = "a";
  input.dispatchEvent(new Event("input", { bubbles: true }));

  setTimeout(() => {
    input.value = "ab";
    input.dispatchEvent(new Event("input", { bubbles: true }));

    const region =
      document.querySelectorAll<HTMLInputElement>("#app input")[1]!;

    region.value = "jp";
    region.dispatchEvent(new Event("input", { bubbles: true }));

    setTimeout(async () => {
      const diagnostics = document.querySelector<HTMLButtonElement>(
        '#app button[aria-label="Widget information and diagnostics"]',
      );

      const initiallyCollapsed =
        diagnostics?.getAttribute("aria-expanded") === "false";

      diagnostics?.click();
      await nextTick();

      const diagnosticsExpanded =
        diagnostics?.getAttribute("aria-expanded") === "true";

      const inspect = [
        ...document.querySelectorAll<HTMLButtonElement>("#app button"),
      ].find((button) => button.textContent?.includes("Inspect stored result"));

      const inspectVisible = !!inspect && inspect.getClientRects().length > 0;

      if (inspectVisible) {
        inspect?.click();
      }

      const refresh = document.querySelector<HTMLButtonElement>(
        '#app button[aria-label="Refresh widget"]',
      );
      refresh?.click();

      setTimeout(() => {
        const text = document.querySelector("#app")?.textContent ?? "";
        const currentInputs = document.querySelectorAll<HTMLInputElement>("#app input");

        const checks = {
          initiallyCollapsed,
          diagnosticsExpanded,
          inspectVisible,
          latestResult: text.includes("ab"),
          artifactLoaded: text.includes("item-0000"),
          noUnavailable: !text.includes("Unavailable"),
          correctCalls: calls.join(",") === ",a,ab,ab",
          correctRegion: observedStates.at(-1)?.region === "jp",
          inputsPreserved: currentInputs[0] === input && input.value === "ab" && currentInputs[1]?.value === "jp",
          diagnosticsPreserved: diagnostics?.getAttribute("aria-expanded") === "true",
          staleRequestAborted: aborted.includes("a"),
          singleArtifactRead: pageCalls === 1,
          savedSnapshot: !!saved.textContent?.includes("saved"),
          liveSubscription: eventURLs.includes(
            "https://api.example.test/v1/widgets/subscriptions/live-fixture/events",
          ),
        };

        document.body.dataset.reactiveChecks = JSON.stringify(checks);

        document.body.dataset.reactiveResult = Object.values(checks).every(
          Boolean,
        )
          ? "pass"
          : "fail";
      }, 420);
    }, 750);
  }, 360);
}, 70);
