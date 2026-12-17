import { createApp, h, ref } from "vue";
import WidgetNode from "../../app/components/widgets/WidgetNode.vue";
import { safeWidgetLink, safeWidgetRoute } from "../../app/types/widgets";
import { createTestImage } from "./widget-test-image";
const calls: string[] = [];
const context = ref({
  sources: {},
  params: {},
  state: {},
  now: 0,
  item: { id: "first" },
  resourceLoader: async (id: string, itemId?: string) => {
    calls.push(`${id}:${itemId}`);
    return createTestImage();
  },
});
const node = {
  type: "column",
  children: [
    { type: "image", label: "Cover", resource_id: "cover", value: "$item.id" },
    {
      type: "file",
      label: "Download cover",
      resource_id: "cover",
      value: "$item.id",
    },
  ],
};
Object.defineProperty(window, "IntersectionObserver", { value: undefined, configurable: true });
createApp({ render: () => h(WidgetNode, { node, context: context.value }) }).mount("#app");
async function waitForImage(previous = "") {
  for (let attempt = 0; attempt < 40; attempt++) {
    const image = document.querySelector<HTMLImageElement>("img");
    if (image?.src.startsWith("blob:") && image.src !== previous) return image;
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  return null;
}

void (async () => {
  const first = (await waitForImage())?.src || "";
  context.value.item.id = "second";
  const image = await waitForImage(first);
  await new Promise((resolve) => setTimeout(resolve, 50));
  const stableCount = calls.length;
  context.value = { ...context.value, now: 1 };
  await new Promise((resolve) => setTimeout(resolve, 100));
  const link = document.querySelector<HTMLAnchorElement>("a[download]");
  const safeTargets =
    safeWidgetRoute("/dashboard?tab=widgets") === "/dashboard?tab=widgets" &&
    safeWidgetRoute("//evil.example") === null &&
    safeWidgetRoute("/%2e%2e/private") === null &&
    safeWidgetLink("https://example.com/watch") !== null &&
    safeWidgetLink("https://localhost/watch") === null &&
    safeWidgetLink("javascript:alert(1)") === null;
  document.body.dataset.resourceResult =
    first.startsWith("blob:") &&
    image?.src.startsWith("blob:") &&
    image.src !== first &&
    image.alt === "Cover" &&
    link?.href.startsWith("blob:") &&
    calls.includes("cover:first") &&
    calls.includes("cover:second") &&
    calls.length === stableCount &&
    safeTargets
      ? "pass"
      : "fail";
})();
