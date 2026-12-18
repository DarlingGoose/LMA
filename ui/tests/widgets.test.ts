import { describe, it, test } from "node:test";
import assert from "node:assert/strict";
import {
  chartBars,
  clockTime,
  formatWidgetValue,
  playbackPosition,
  resolveWidgetPath,
  safeWidgetImageUrl,
  widgetColumns,
  widgetRows,
} from "../app/types/widgets.ts";
import { renderSafeMarkdown } from "../app/utils/markdown.ts";
import {
  acquireWidgetSubscription,
  widgetRetryDelay,
  widgetSubscriptionCount,
} from "../app/utils/widgetSubscriptions.ts";
import {
  parseWidgetLayout,
  widgetLayoutKey,
} from "../app/utils/widgetLayout.ts";

describe("widget placement references", () => {
  it("restores only bounded instance IDs within the chosen project", () => {
    const id = "3c03dfa7-6d52-4517-af29-f54094a64b2f";
    assert.notEqual(widgetLayoutKey("project-a"), widgetLayoutKey("project-b"));
    assert.deepEqual(
      parseWidgetLayout(JSON.stringify({ canvas: id, side_panel: "<script>" })),
      { canvas: id, canvas_widgets: [{ instance_id: id }] },
    );
    assert.deepEqual(
      parseWidgetLayout(
        JSON.stringify({ canvas: id, canvas_conversation: id }),
      ),
      { canvas: id, canvas_conversation: id, canvas_widgets: [{ instance_id: id, conversation_id: id }] },
    );
    assert.deepEqual(parseWidgetLayout("{bad"), {});
    assert.deepEqual(parseWidgetLayout("x".repeat(300)), {});
  });

  it("restores multiple pinned widgets and migrates a previous single pin", () => {
    const first = "3c03dfa7-6d52-4517-af29-f54094a64b2f";
    const second = "2c782efd-07f6-421d-853e-cfa380e51747";
    assert.deepEqual(parseWidgetLayout(JSON.stringify({ side_panel: first })), {
      side_panel: first,
      side_panels: [{ instance_id: first }],
    });
    assert.deepEqual(parseWidgetLayout(JSON.stringify({ side_panels: [
      { instance_id: first }, { instance_id: second }, { instance_id: first }, { instance_id: "<script>" },
    ] })).side_panels, [{ instance_id: first }, { instance_id: second }]);
    assert.deepEqual(parseWidgetLayout(JSON.stringify({ canvas_widgets: [
      { instance_id: first, size: 'wide', height: 2 }, { instance_id: second, size: 'bad', height: 9 }, { instance_id: first },
    ] })).canvas_widgets, [{ instance_id: first, size: 'wide', height: 2 }, { instance_id: second }]);
  });
});

describe("generic widget content", () => {
  it("resolves scoped bindings, formats values, and bounds collections", () => {
    const context = {
      sources: { gpu: { load: 0.42 } },
      params: {},
      state: {},
      item: { name: "Card" },
    };
    assert.equal(resolveWidgetPath("$sources.gpu.load", context), 0.42);
    assert.equal(resolveWidgetPath("$item.name", context), "Card");
    assert.equal(
      resolveWidgetPath("$item.__proto__.toString", context),
      undefined,
    );
    assert.equal(formatWidgetValue(undefined, "number"), "Unavailable");
    assert.equal(formatWidgetValue(0.42, "percent"), "42%");
    const rows = widgetRows(
      Array.from({ length: 200 }, (_, i) => ({ label: `GPU ${i}`, value: i })),
    );
    assert.equal(rows.length, 100);
    assert.deepEqual(widgetColumns(rows), ["label", "value"]);
    assert.equal(chartBars(rows).length, 32);
  });
  it("blocks unsafe image URLs and markup", () => {
    assert.equal(
      safeWidgetImageUrl("javascript:alert(1)", "https://example.test"),
      null,
    );
    assert.equal(
      safeWidgetImageUrl("//evil.test/images/p.png", "https://example.test"),
      null,
    );
    assert.equal(
      safeWidgetImageUrl("/images/p.png", "https://example.test"),
      "https://example.test/images/p.png",
    );
    assert.equal(
      safeWidgetImageUrl(
        "https://is1-ssl.mzstatic.com/image/thumb/album/cover.jpg",
        "https://example.test",
      ),
      "https://is1-ssl.mzstatic.com/image/thumb/album/cover.jpg",
    );
    assert.equal(
      safeWidgetImageUrl(
        "https://is1-ssl.mzstatic.com.evil.test/image/thumb/cover.jpg",
        "https://example.test",
      ),
      null,
    );
    const html = renderSafeMarkdown(
      "<script>alert(1)</script> [bad](javascript:alert(1))",
    );
    assert.ok(!html.includes("<script>"));
    assert.ok(!html.includes('href="javascript:'));
  });
  it("advances playback time between polls and stops at the duration", () => {
    const stamp = "2026-12-12T12:00:00Z";
    assert.deepEqual(
      playbackPosition(12, 100, true, stamp, Date.parse(stamp) + 3000),
      { current: 15, duration: 100, percent: 15 },
    );
    assert.equal(
      playbackPosition(12, 100, false, stamp, Date.parse(stamp) + 3000)
        ?.current,
      12,
    );
    assert.equal(
      playbackPosition(99, 100, true, stamp, Date.parse(stamp) + 3000)?.current,
      100,
    );
    assert.equal(clockTime(75), "1:15");
  });
});

describe("shared widget subscriptions", () => {
  it("backs off for gateway and opaque network failures", () => {
    assert.equal(widgetRetryDelay(2, 1, 502), 60000);
    assert.equal(widgetRetryDelay(2, 1, undefined), 60000);
    assert.equal(widgetRetryDelay(2, 1, 404), 4000);
  });
  it("shares and releases a subscription, including a late server response", async () => {
    let posts = 0;
    let deletes = 0;
    let resolvePost!: (value: {
      subscription_id: string;
      snapshot: { status: string; data: number };
    }) => void;
    const pending = new Promise<{
      subscription_id: string;
      snapshot: { status: string; data: number };
    }>((resolve) => {
      resolvePost = resolve;
    });
    const request = async <T>(
      _path: string,
      options?: { method?: string },
    ): Promise<T> => {
      if (options?.method === "POST") {
        posts++;
        return (await pending) as T;
      }
      if (options?.method === "DELETE") {
        deletes++;
        return {} as T;
      }
      return { snapshot: { status: "ready", data: 1 } } as T;
    };
    const a = acquireWidgetSubscription(
      "same",
      request,
      "/subscribe",
      {},
      60,
      () => {},
    );
    const b = acquireWidgetSubscription(
      "same",
      request,
      "/subscribe",
      {},
      60,
      () => {},
    );
    assert.equal(posts, 1);
    assert.equal(widgetSubscriptionCount(), 1);
    a();
    assert.equal(widgetSubscriptionCount(), 1);
    b();
    resolvePost({
      subscription_id: "late",
      snapshot: { status: "ready", data: 1 },
    });
    await new Promise((resolve) => setTimeout(resolve, 0));
    assert.equal(widgetSubscriptionCount(), 0);
    assert.equal(deletes, 1);
  });
});
test("formats media durations and reading progress", () => {
  assert.equal(clockTime(0), "0:00");
  assert.equal(clockTime(65), "1:05");
  assert.equal(clockTime(3599), "59:59");
  assert.equal(clockTime(3600), "1:00:00");
  assert.equal(clockTime(3665), "1:01:05");
  assert.equal(clockTime(-10), "0:00");
  assert.equal(clockTime(Number.NaN), "Unavailable");
  assert.equal(clockTime(Number.POSITIVE_INFINITY), "Unavailable");

  assert.equal(formatWidgetValue(0, "percent"), "0%");
  assert.equal(formatWidgetValue(0.6, "percent"), "60%");
  assert.equal(formatWidgetValue(1, "percent"), "100%");
  assert.equal(formatWidgetValue(undefined, "percent"), "Unavailable");
});
