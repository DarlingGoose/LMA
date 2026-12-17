import { createApp, h, reactive, nextTick } from "vue";
import WidgetNode from "../../app/components/widgets/WidgetNode.vue";

const books = Array.from({ length: 1200 }, (_, index) => ({
  id: `b${index}`,
  title: `Book ${index}`,
  author: "Author",
}));
const games = [
  { id: "g1", title: "Chess", players: 2 },
  { id: "g2", title: "Go", players: 2 },
];
const media = Array.from({ length: 6 }, (_, index) => ({
  id: `m${index}`,
  title: index === 1 ? "A much longer video title that wraps across several lines in a narrow card" : `Video ${index}`,
}));
const context = reactive({
  sources: {
    books,
    games,
    media,
    pages: { items: [{ id: "p1", title: "Page one" }], next_cursor: "second" },
  },
  params: {},
  state: {} as Record<string, unknown>,
  status: { books: "", games: "", pages: "" },
  errors: { books: "", games: "", pages: "" },
});
const root = {
  type: "column",
  children: [
    {
      type: "list",
      label: "Books",
      items: "$sources.books",
      item_key: "id",
      page_size: 25,
      selectable: true,
      filter_fields: ["title"],
      sort_fields: ["title"],
      detail: { type: "text", value: "$item.author" },
      children: [{ type: "text", value: "$item.title" }],
    },
    {
      type: "table",
      label: "Games",
      items: "$sources.games",
      item_key: "id",
      selectable: true,
      detail: { type: "text", value: "$item.title" },
    },
    {
      type: "list",
      label: "Pages",
      items: "$sources.pages.items",
      item_key: "id",
      id: "cursor",
      next_cursor: "$sources.pages.next_cursor",
    },
    { type: "chart", label: "Players", items: "$sources.games" },
    {
      type: "form",
      label: "Find a date",
      action_id: "submit",
      children: [{ type: "date", id: "day", label: "Day" }],
    },
    {
      type: "list",
      variant: "grid",
      label: "Book grid",
      items: "$sources.media",
      item_key: "id",
      caption_field: "title",
      page_size: 6,
      selectable: true,
      children: [{ type: "text", value: "$item.title", variant: "title" }],
    },
    {
      type: "list",
      variant: "carousel",
      label: "Book carousel",
      items: "$sources.books",
      item_key: "id",
      caption_field: "title",
      page_size: 6,
      selectable: true,
      children: [{ type: "text", value: "$item.title" }],
    },
  ],
};
window.addEventListener("error", (event) => {
  document.body.dataset.collectionError =
    event.message || "Unknown browser error";
});

window.addEventListener("unhandledrejection", (event) => {
  document.body.dataset.collectionError = String(event.reason);
});
let submissions = 0;
createApp({
  render: () =>
    h(WidgetNode, {
      node: root,
      context,
      onInput: (id: string, value: string) => {
        context.state[id] = value;
        if (id === "cursor")
          context.sources.pages = value
            ? { items: [{ id: "p2", title: "Page two" }], next_cursor: "" }
            : {
                items: [{ id: "p1", title: "Page one" }],
                next_cursor: "second",
              };
      },
      onAction: (id: string) => {
        if (id === "submit") submissions++;
      },
    }),
}).mount("#app");
setTimeout(async () => {
  const sections = [...document.querySelectorAll("section")];
  const book = sections.find(
    (section) => section.getAttribute("aria-label") === "Books",
  )!;
  const game = sections.find(
    (section) => section.getAttribute("aria-label") === "Games",
  )!;
  const pages = sections.find(
    (section) => section.getAttribute("aria-label") === "Pages",
  )!;
  const first = book.querySelector<HTMLButtonElement>('[data-row-index="0"]')!;
  first.focus();
  first.dispatchEvent(
    new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true }),
  );
  await nextTick();
  const keyboard =
    document.activeElement === book.querySelector('[data-row-index="1"]');
  first.click();
  await nextTick();
  const selected =
    first.getAttribute("aria-pressed") === "true" &&
    book.textContent?.includes("Author");
  book.querySelector<HTMLButtonElement>('[aria-label="Back to Books"]')!.click();
  await nextTick();
  const backToBooks =
    book.querySelector('[aria-label="Books details"]') === null &&
    first.getAttribute("aria-pressed") === "false" &&
    document.activeElement === first;
  first.click();
  await nextTick();
  const filter = book.querySelector<HTMLInputElement>('input[type="search"]')!;
  filter.value = "Book 0";
  filter.dispatchEvent(new Event("input", { bubbles: true }));
  await nextTick();
  const stable = book.querySelector('[aria-pressed="true"]') !== null;
  filter.value = "";
  filter.dispatchEvent(new Event("input", { bubbles: true }));
  await nextTick();
  const next = [...book.querySelectorAll("button")].find(
    (button) => button.textContent?.trim() === "Next",
  )!;
  next.click();
  await nextTick();
  const paging =
    book.textContent?.includes("26–50 of 1000") &&
    book.querySelectorAll("li").length === 25;
  const table =
    game.querySelector("table") &&
    game.querySelector("caption") &&
    game.querySelectorAll('th[scope="col"]').length > 1;
  game.querySelector<HTMLButtonElement>('[data-row-index="0"]')!.click();
  await nextTick();
  const detail = game.textContent?.includes("Chess");
  const date = document.querySelector<HTMLInputElement>('input[type="date"]')!;
  date.value = "2026-12-14";
  date.dispatchEvent(new Event("change", { bubbles: true }));
  await nextTick();
  document
    .querySelector<HTMLFormElement>("form")!
    .dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
  await nextTick();
  const form = submissions === 1 && context.state.day === "2026-12-14";
  context.sources.games = [] as any;
  context.status.games = "loading";
  await nextTick();
  const loading = game.textContent?.includes("Loading Games");
  context.status.games = "error";
  context.errors.games = "Catalog unavailable";
  await nextTick();
  const error = game
    .querySelector('[role="alert"]')
    ?.textContent?.includes("Catalog unavailable");
  context.status.games = "";
  context.sources.games = games;
  await nextTick();
  context.sources.games = [
    { id: "g2", title: "Go", players: 2 },
    { id: "g1", title: "Chess", players: 2 },
  ];
  await nextTick();
  const stableGame =
    game.querySelector('[aria-pressed="true"]')?.getAttribute("aria-label") ===
    "Select Chess";
  const pageNext = [...pages.querySelectorAll("button")].find(
    (button) => button.textContent?.trim() === "Next",
  )!;
  const pagePrevious = [...pages.querySelectorAll("button")].find(
    (button) => button.textContent?.trim() === "Previous",
  )!;
  pageNext.click();
  await nextTick();
  const cursorNext =
    pages.textContent?.includes("Page two") &&
    context.state.cursor === "second";
  pagePrevious.click();
  await nextTick();
  const cursorPrevious =
    pages.textContent?.includes("Page one") && context.state.cursor === "";
  const responsive =
    document.documentElement.scrollWidth <= window.innerWidth + 1;
  const grid = document.querySelector<HTMLElement>(
    'section[aria-label="Book grid"]',
  )!;

  const carousel = document.querySelector<HTMLElement>(
    'section[aria-label="Book carousel"]',
  )!;

  const gridList = grid.querySelector("ul")!;
  const carouselList = carousel.querySelector("ul")!;

  const gridLayout =
    getComputedStyle(gridList).display === "grid" &&
    gridList.querySelectorAll("li").length === 6;
  const gridCards = [...gridList.querySelectorAll<HTMLElement>("li")];
  const equalCardHeights = gridCards.length === 6 &&
    Math.abs(gridCards[0]!.getBoundingClientRect().height - gridCards[1]!.getBoundingClientRect().height) < 1 &&
    getComputedStyle(gridCards[1]!.querySelector<HTMLElement>(".widget-media-title")!).overflow === "hidden";

  const carouselLayout =
    getComputedStyle(carouselList).gridAutoFlow === "column" &&
    getComputedStyle(carouselList).overflowX === "auto" &&
    carouselList.querySelectorAll("li").length === 6;

  // Verify layout responds to container width.
  grid.style.width = "280px";
  await nextTick();

  const narrowColumns =
    getComputedStyle(gridList).gridTemplateColumns.split(" ").length;

  grid.style.width = "480px";
  await nextTick();

  const wideColumns =
    getComputedStyle(gridList).gridTemplateColumns.split(" ").length;

  grid.style.width = "";

  const containerResponsive = narrowColumns < wideColumns;

  carousel.style.width = "280px";
  await nextTick();

  const carouselOverflow = carouselList.scrollWidth > carouselList.clientWidth;

  const carouselFirst = carousel.querySelector<HTMLButtonElement>(
    '[data-row-index="0"]',
  )!;

  carouselFirst.focus();

  carouselFirst.dispatchEvent(
    new KeyboardEvent("keydown", {
      key: "ArrowRight",
      bubbles: true,
    }),
  );

  await nextTick();

  const carouselKeyboard =
    document.activeElement === carousel.querySelector('[data-row-index="1"]');

  carousel.style.width = "";

  document.body.dataset.collectionLayouts = JSON.stringify({
    gridLayout,
    carouselLayout,
    containerResponsive,
    carouselOverflow,
    carouselKeyboard,
  });
  document.body.dataset.collectionResult =
    keyboard &&
    selected &&
    backToBooks &&
    stable &&
    paging &&
    table &&
    detail &&
    form &&
    loading &&
    error &&
    stableGame &&
    cursorNext &&
    cursorPrevious &&
    responsive &&
    gridLayout &&
    equalCardHeights &&
    carouselLayout &&
    containerResponsive &&
    carouselOverflow &&
    carouselKeyboard &&
    !!document.querySelector("figure figcaption")
      ? "pass"
      : "fail";
}, 100);
