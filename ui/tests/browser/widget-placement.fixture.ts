import { createApp, h, ref } from "vue";
import WidgetHost from "../../app/components/widgets/WidgetHost.vue";
import WidgetNode from "../../app/components/widgets/WidgetNode.vue";
import WidgetPlacementBar from "../../app/components/widgets/WidgetPlacementBar.vue";
import { registerWidgetTestComponents } from "./widget-test-components";
const documentValue = ref({
  content: "before edit",
  language: "go",
  title: "main.go",
});
const requests: Array<{ path: string; document?: { content: string } }> = [];
const placements: string[] = [];
Object.assign(globalThis, {
  useRuntimeConfig: () => ({ public: { apiBase: "" } }),
  $fetch: async (
    path: string,
    options: { body?: { document?: { content: string } } },
  ) => {
    requests.push({ path, document: options.body?.document });
    if (path.endsWith("/approve")) return { approval_id: "fixture-approval" };
    if (path.endsWith("/invoke"))
      return { result: { content: [{ type: "text", text: "{}" }] } };
    throw new Error(`Unexpected request ${path}`);
  },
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
});

const definition = {
  id: "document",
  name: "Document widget",
  revision: 1,
  actions: [
    {
      id: "inspect_canvas",
      tool: "inspect",
      host_button: true,
      label: "Inspect Canvas",
      confirm: true,
      confirm_text: "Inspect this exact document?",
      document_input: true,
    },
  ],
  root: { type: "text", text: "Document" },
};
registerWidgetTestComponents(createApp({
  render: () =>
    h(WidgetHost, {
      connectorId: "connector",
      pluginId: "plugin",
      definition,
      canvasDocument: documentValue.value,
    }),
}))
  .component("WidgetsWidgetNode", WidgetNode)
  .mount("#app");
registerWidgetTestComponents(
createApp({
  render: () =>
    h(WidgetPlacementBar, {
      placement: "chat",
      dashboardDestination: "overview",
      dashboards: [],
      onPlace: (placement: string) => placements.push(placement),
      onPinDashboard: () => placements.push("dashboard"),
    }),
})).mount("#placement");

setTimeout(() => {
  const button = [
    ...document.querySelectorAll<HTMLButtonElement>("#app button"),
  ].find((item) => item.textContent?.includes("Inspect Canvas"));
  button?.click();
  setTimeout(() => {
    documentValue.value = { ...documentValue.value, content: "after edit" };
    const confirm = [
      ...document.querySelectorAll<HTMLButtonElement>("dialog button"),
    ].find((item) => item.textContent?.includes("Confirm"));
    confirm?.click();
    const canvas = [
      ...document.querySelectorAll<HTMLButtonElement>("#placement button"),
    ].find((item) => item.textContent?.includes("Open in Canvas"));
    canvas?.click();
    setTimeout(() => {
      document.body.dataset.placementResult =
        requests.length === 2 &&
        requests.every((item) => item.document?.content === "before edit") &&
        placements.join(",") === "canvas" &&
        document.querySelector("dialog[open]") === null
          ? "pass"
          : "fail";
    }, 150);
  }, 100);
}, 80);
