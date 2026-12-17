import { createApp, defineComponent, h, nextTick, ref } from "vue";
import WidgetHost from "../../app/components/widgets/WidgetHost.vue";
import WidgetParameterForm from "../../app/components/widgets/WidgetParameterForm.vue";
import { registerWidgetTestComponents } from "./widget-test-components";

const calls: string[] = [];
const equalValues = ref<Record<string, unknown>>({});
Object.assign(globalThis, {
  useRuntimeConfig: () => ({ public: { apiBase: "https://api.example.test" } }),
  $fetch: async (path: string, options: { body?: { parameters?: { id?: string } } }) => {
    if (!path.endsWith("/snapshot")) throw new Error("unexpected request");
    calls.push(`${path}:${options.body?.parameters?.id}`);
    return { status: "ready", data: { name: "Selected detail" }, timestamp: new Date().toISOString() };
  },
  IntersectionObserver: class {
    observe() {} // A manual Load widget must work before intersection is reported.
    disconnect() {}
  },
});

const Selector = defineComponent({
  emits: ["update:modelValue"],
  setup(_, { emit }) {
    return () => h("button", { type: "button", onClick: () => emit("update:modelValue", "selected-id") }, "Choose item");
  },
});
const Field = defineComponent({
  setup(_, { slots }) {
    return () => h("div", slots.default?.());
  },
});

const definition = {
  id: "book",
  name: "Book details",
  revision: 2,
  parameters: { id: { type: "string", required: true } },
  parameter_selectors: { id: { label: "Book", tool: "search_books", arguments: { query: "$query" } } },
  sources: [{ id: "details", tool: "get_book", refresh: "manual", arguments: { id: "$params.id" } }],
  root: { type: "text", value: "$sources.details.name" },
};
const app = registerWidgetTestComponents(createApp({
  render: () => h(WidgetHost, { connectorId: "fixture", pluginId: "library", definition, parameters: equalValues.value }),
}));
app.component("WidgetsWidgetParameterForm", WidgetParameterForm);
app.component("WidgetsWidgetParameterSelector", Selector);
app.component("UFormField", Field);
app.component("WidgetsWidgetNode", defineComponent({
  props: { context: Object },
  setup(props) { return () => h("div", String((props.context as any)?.sources?.details?.name ?? "")); },
}));
app.mount("#app");

void (async () => {
  await nextTick();
  (Array.from(document.querySelectorAll("button")).find(button => button.textContent === "Choose item"))?.click();
  await nextTick();
  const loadBefore = Array.from(document.querySelectorAll("button")).find(button => button.textContent?.includes("Load widget"));
  const retained = loadBefore && !loadBefore.disabled;
  equalValues.value = {};
  await nextTick();
  const loadAfter = Array.from(document.querySelectorAll("button")).find(button => button.textContent?.includes("Load widget"));
  const stillRetained = loadAfter && !loadAfter.disabled;
  loadAfter?.click();
  await new Promise(resolve => setTimeout(resolve, 50));
  document.body.dataset.detailsResult = retained && stillRetained && calls.length === 1 && calls[0]?.endsWith(":selected-id") && document.body.textContent?.includes("Selected detail") ? "pass" : "fail";
})();
