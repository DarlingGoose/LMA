import { createApp, h, nextTick, reactive } from "vue";
import WidgetNode from "../../app/components/widgets/WidgetNode.vue";
import { createTestImage } from "./widget-test-image";
const calls: string[] = [];
const context = reactive({
  sources: {
    chapter: {
      pages: [
        { id: "p1", title: "First" },
        { id: "p2", title: "Second" },
        { id: "p3", title: "Third" },
      ],
    },
  },
  params: {},
  state: {},
  resourceLoader: async (_id: string, itemId?: string) => {
    calls.push(itemId || "");
    return createTestImage();
  },
});
const node = {
  type: "column",
  children: [
    {
      type: "gallery",
      label: "Reader",
      variant: "reader",
      items: "$sources.chapter.pages",
      item_key: "id",
      caption_field: "title",
      resource_id: "page",
    },
    {
      type: "gallery",
      label: "Covers",
      variant: "grid",
      items: "$sources.chapter.pages",
      item_key: "id",
      caption_field: "title",
      resource_id: "page",
      page_size: 2,
    },
  ],
};
Object.defineProperty(window, "IntersectionObserver", { value: undefined, configurable: true });
createApp({ render: () => h(WidgetNode, { node, context }) }).mount("#app");
async function waitForFirstImage() {
  for (let attempt = 0; attempt < 40; attempt++) {
    if (calls.includes("p1")) return;
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
}

void (async () => {
  await waitForFirstImage();
  const reader = document.querySelector<HTMLElement>(
    'section[aria-label="Reader"]',
  )!;
  const covers = document.querySelector<HTMLElement>(
    'section[aria-label="Covers"]',
  )!;
  const first = reader.textContent?.includes("1 / 3") && calls.includes("p1");
  Array.from(reader.querySelectorAll("button"))
    .find((button) => button.textContent?.trim() === "Next")
    ?.click();
  await nextTick();
  const second =
    reader.textContent?.includes("2 / 3") &&
    reader.textContent?.includes("Second");
  const zoom = [...reader.querySelectorAll("button")].find(
    (button) => button.getAttribute("aria-label") === "Zoom in",
  );
  zoom?.click();
  await nextTick();
  const enlarged = reader.textContent?.includes("125%");
  covers
    .querySelector<HTMLButtonElement>('button[aria-label="Open First"]')
    ?.click();
  await nextTick();
  const opened =
    covers.textContent?.includes("Back to gallery") &&
    covers.textContent?.includes("1 / 3");
  Array.from(covers.querySelectorAll("button"))
    .find((button) => button.textContent?.trim() === "Back to gallery")
    ?.click();
  await nextTick();
  const returned = Boolean(
    covers.querySelector('button[aria-label="Open First"]'),
  );
  document.body.dataset.galleryResult =
    first && second && enlarged && opened && returned ? "pass" : "fail";
})();
