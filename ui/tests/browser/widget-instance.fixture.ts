import { createApp, h, nextTick } from "vue";
import WidgetHost from "../../app/components/widgets/WidgetHost.vue";
import WidgetNode from "../../app/components/widgets/WidgetNode.vue";
import { registerWidgetTestComponents } from "./widget-test-components";
let version = 1;
let saved = { query: "first" };
let humanWrites = 0;
(globalThis as any).useRuntimeConfig = () => ({ public: { apiBase: "" } });
(globalThis as any).$fetch = async (
  path: string,
  options: {
    method?: string;
    body?: { expected_version?: number; state?: typeof saved };
  },
) => {
  if (
    path === "/v1/widget-instances/instance-fixture" &&
    options.method === "GET"
  )
    return { state_version: version, state: saved };
  if (
    path === "/v1/widget-instances/instance-fixture/state" &&
    options.method === "POST"
  ) {
    if (options.body?.expected_version !== version)
      throw new Error("State changed");
    saved = options.body.state || saved;
    version++;
    humanWrites++;
    return { state_version: version, state: saved };
  }
  throw new Error(`Unexpected widget request: ${path}`);
};
const definition = {
  id: "fixture",
  name: "Shared search",
  revision: 1,
  state: { query: { type: "string" } },
  root: { type: "input", id: "query", label: "Query" },
};
const app = createApp({
  render: () =>
    h(WidgetHost, {
      instanceId: "instance-fixture",
      connectorId: "connector",
      pluginId: "plugin",
      definition,
    }),
});
app.component("WidgetsWidgetNode", WidgetNode);
registerWidgetTestComponents(app);
app.mount("#app");
setTimeout(async () => {
  const input = document.querySelector<HTMLInputElement>(
    'input[aria-label="Query"], input[type="search"]',
  )!;
  const first =
    input?.value === "first" &&
    !!input.closest('section[aria-label="Shared search"]');
  saved = { query: "agent change" };
  version = 2;
  setTimeout(async () => {
    await nextTick();
    const fromAgent = input.value === "agent change";
    input.value = "human change";
    input.dispatchEvent(new Event("input", { bubbles: true }));
    setTimeout(() => {
      document.body.dataset.instanceResult =
        first &&
        fromAgent &&
        saved.query === "human change" &&
        version === 3 &&
        humanWrites === 1
          ? "pass"
          : "fail";
    }, 600);
  }, 2300);
}, 150);
