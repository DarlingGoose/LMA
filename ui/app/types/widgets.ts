import type { WidgetPlaybackLoader } from "../utils/widgetPlayback";

export interface WidgetPlaybackEvent {
  item_id: string;
  position_seconds: number;
  duration_seconds: number;
  finished: boolean;
  event: "play" | "progress" | "pause" | "seek" | "ended" | "close";
}

export interface WidgetNode {
  id?: string;
  type: string;
  component_id?: string;
  component_version?: string;
  props?: Record<string, string>;
  slots?: Record<string, WidgetNode[]>;
  slot?: string;
  events?: Record<string, string>;
  label?: string;
  icon?: string;
  text?: string;
  value?: string;
  items?: string;
  options?: string;
  option_label?: string;
  option_value?: string;
  item_key?: string;
  caption_field?: string;
  page_size?: number;
  sort_fields?: string[];
  filter_fields?: string[];
  next_cursor?: string;
  selectable?: boolean;
  detail?: WidgetNode;
  placeholder?: string;
  visible?: string;
  action_id?: string;
  resource_id?: string;
  format?: "text" | "number" | "percent" | "bytes" | "duration" | "date";
  unit?: string;
  min?: number;
  max?: number;
  max_value?: string;
  running?: string;
  max_scale?: number;
  image_size?: "small" | "medium" | "large" | "full";
  aspect_ratio?: "auto" | "1:1" | "2:3" | "3:2" | "4:3" | "16:9";
  object_fit?: "cover" | "contain";
  fallback_icon?:
    | "image"
    | "book"
    | "video"
    | "music"
    | "file"
    | "user"
    | "image-off";
  media_version?: 1;
  provider?: "youtube" | "file" | "hls";
  poster_resource_id?: string;
  poster_item?: string;
  title?: string;
  duration?: string;
  resume_position?: string;
  description?: string;
  progress_action_id?: string;
  allow_download?: boolean;
  variant?: "default" | "title" | "muted" | "reader" | "carousel" | "grid";
  children?: WidgetNode[];
}
export interface WidgetParameterSelector {
  label?: string;
  tool: string;
  arguments?: Record<string, unknown>;
  items: string;
  value: string;
  label_field: string;
  description_field?: string;
  debounce_ms?: number;
  min_query_length?: number;
  max_query_length?: number;
}

export interface WidgetSelectorOption {
  value: string;
  label: string;
  description?: string;
}

export interface WidgetSelectorResponse {
  options: WidgetSelectorOption[];
  truncated: boolean;
}
export interface WidgetSource {
  id: string;
  internal?: boolean;
  tool: string;
  arguments?: Record<string, unknown>;
  decoder?: "json" | "text";
  refresh?: "manual" | "polling" | "event" | "stream";
  event?: {
    version: 1;
    adapter: "http_sse" | "websocket_json" | "socketio" | "metric_sampler";
    path?: string;
    types?: string[];
    delivery?: "payload" | "snapshot";
    metric?: "system" | "gpu";
    engine_io?: 3 | 4;
  };
  interval_seconds?: number;
  when?: string;
  debounce_ms?: number;
}

export interface WidgetAction {
  id: string;
  host_button?: boolean;
  label?: string;
  confirm_text?: string;
  document_input?: boolean;
  kind?:
    | "tool"
    | "refresh"
    | "state"
    | "navigate"
    | "dialog"
    | "copy"
    | "download"
    | "link"
    | "auth"
    | "send_to_chat";
  tool?: string;
  arguments?: Record<string, unknown>;
  target?: string;
  value?: unknown;
  confirm?: boolean;
  background_progress?: boolean;
  result_source?: string;
  refresh_sources?: string[];
}

export interface WidgetResourceResolver {
  tool: string;
  arguments?: Record<string, unknown>;
  url_field: string;
  authorization_field?: string;
  expires_at_field?: string;
}

export interface WidgetResource {
  resolver?: WidgetResourceResolver;
  id: string;
  kind?: "https" | "connector_file";
  origin: string;
  source: string;
  path: string;
  item_key?: string;
  url_field?: string;
  mime_types: string[];
  max_bytes?: number;
}

export interface WidgetDefinition {
  id: string;
  name: string;
  description?: string;
  revision: number;
  component_dependencies?: Array<{ id: string; version: string }>;
  parameter_selectors?: Record<string, WidgetParameterSelector>;
  parameters?: Record<
    string,
    {
      type: string;
      default?: string;
      required?: boolean;
      description?: string;
      enum?: string[];
      minimum?: number;
      maximum?: number;
      max_length?: number;
    }
  >;
  state?: Record<
    string,
    {
      type: string;
      enum?: string[];
      minimum?: number;
      maximum?: number;
      max_length?: number;
    }
  >;
  sources?: WidgetSource[];
  resources?: WidgetResource[];
  actions?: WidgetAction[];
  root: WidgetNode;
  view?: {
    package_id: string;
    entry: string;
    version: string;
    digest: string;
    capabilities?: Array<
      "snapshot" | "subscribe" | "invoke" | "resize" | "navigate"
    >;
  };
}

export interface WidgetBlock {
  instance_id: string;
  placement?: "chat" | "canvas" | "side_panel" | "dashboard";
  preferred_size?: "compact" | "normal" | "wide";
  connector_id: string;
  plugin_id: string;
  widget_id: string;
  revision: number;
  parameters?: Record<string, unknown>;
  mode: "live" | "snapshot";
  label: string;
  snapshot?: Record<string, { data: unknown; timestamp: string }>;
}

export interface WidgetContext {
  sources: Record<string, unknown>;
  params: Record<string, unknown>;
  state: Record<string, unknown>;
  item?: unknown;
  event?: unknown;
  updated?: Record<string, string>;
  status?: Record<string, string>;
  errors?: Record<string, string>;
  resourceLoader?: (
    id: string,
    itemId?: string,
    signal?: AbortSignal,
  ) => Promise<{ url: string; mime: string }>;
  resourceIdentity?: string;
  videoStreamUrl?: (id: string, itemId?: string) => string;
  playbackLoader?: WidgetPlaybackLoader;
  playbackContextKey?: string;
  playbackEvent?: (actionId: string, event: WidgetPlaybackEvent, contextKey?: string) => void;
  now?: number;
}

export function playbackPosition(
  seconds: unknown,
  duration: unknown,
  playing: unknown,
  updated: string | undefined,
  now: number,
): { current: number; duration: number; percent: number } | null {
  const base = Number(seconds);
  const total = Number(duration);
  if (!Number.isFinite(base) || !Number.isFinite(total) || total <= 0)
    return null;
  const stamp = updated ? Date.parse(updated) : Number.NaN;
  const advance =
    (playing === "playing" || playing === true) && Number.isFinite(stamp)
      ? Math.max(0, Math.min(30, (now - stamp) / 1000))
      : 0;
  const current = Math.min(total, Math.max(0, base + advance));
  return { current, duration: total, percent: (current / total) * 100 };
}

export function clockTime(seconds: number): string {
  if (!Number.isFinite(seconds)) return "Unavailable";

  const value = Math.floor(Math.max(0, seconds));
  const hours = Math.floor(value / 3600);
  const minutes = Math.floor((value % 3600) / 60);
  const remainder = value % 60;

  const pad = (n: number) => String(n).padStart(2, "0");

  return hours > 0
    ? `${hours}:${pad(minutes)}:${pad(remainder)}`
    : `${minutes}:${pad(remainder)}`;
}

export function resolveWidgetPath(
  path: string | undefined,
  context: WidgetContext,
): unknown {
  if (
    !path ||
    !/^\$(sources|params|state|item|event)(\.[A-Za-z_][A-Za-z0-9_]*)+$/.test(
      path,
    )
  )
    return undefined;
  const [scope, ...parts] = path.slice(1).split(".");
  let value: unknown =
    scope === "item"
      ? context.item
      : scope === "event"
        ? context.event
        : context[scope as "sources" | "params" | "state"];
  for (const part of parts) {
    if (
      value === null ||
      typeof value !== "object" ||
      Array.isArray(value) ||
      !Object.prototype.hasOwnProperty.call(value, part)
    )
      return undefined;
    value = (value as Record<string, unknown>)[part];
  }
  return value;
}

export function resolveWidgetArguments(
  value: unknown,
  context: WidgetContext,
): unknown {
  if (typeof value === "string" && value.startsWith("$"))
    return resolveWidgetPath(value, context);
  if (Array.isArray(value))
    return value.map((item) => resolveWidgetArguments(item, context));
  if (value && typeof value === "object") {
    return Object.fromEntries(
      Object.entries(value).map(([key, item]) => [
        key,
        resolveWidgetArguments(item, context),
      ]),
    );
  }
  return value;
}

export function widgetText(value: unknown): string {
  if (value === null || value === undefined || value === "")
    return "Unavailable";
  if (typeof value === "string") return value.slice(0, 2000);
  if (typeof value === "number" || typeof value === "boolean")
    return String(value);
  return JSON.stringify(value).slice(0, 2000);
}

export function formatWidgetValue(
  value: unknown,
  format: WidgetNode["format"] = "text",
  unit = "",
): string {
  if (value === null || value === undefined || value === "")
    return "Unavailable";
  let result: string;
  if (format === "date") {
    const date = new Date(value as string | number);
    result = Number.isNaN(date.getTime())
      ? "Unavailable"
      : date.toLocaleString();
  } else if (format !== "text") {
    const number = typeof value === "number" ? value : Number(value);
    if (!Number.isFinite(number)) return "Unavailable";
    if (format === "bytes") {
      const magnitude =
        number === 0
          ? 0
          : Math.min(
              4,
              Math.max(
                0,
                Math.floor(Math.log(Math.abs(number)) / Math.log(1024)),
              ),
            );
      result = `${new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 }).format(number / 1024 ** magnitude)} ${["B", "KiB", "MiB", "GiB", "TiB"][magnitude]}`;
    } else if (format === "duration") result = clockTime(number);
    else
      result =
        new Intl.NumberFormat(undefined, {
          maximumFractionDigits: format === "percent" ? 1 : 2,
        }).format(format === "percent" ? number * 100 : number) +
        (format === "percent" ? "%" : "");
  } else result = widgetText(value);
  return result === "Unavailable" || !unit
    ? result
    : `${result} ${unit.slice(0, 32)}`;
}

export function safeWidgetImageUrl(
  value: unknown,
  origin: string,
): string | null {
  if (typeof value !== "string" || value.length > 2048 || value.includes("\\"))
    return null;
  try {
    const url = new URL(value, origin);
    if (
      /^https:\/\/is\d+(?:-ssl)?\.mzstatic\.com\/image\/thumb\//.test(
        url.href,
      ) &&
      !url.username &&
      !url.password
    )
      return url.href;
    if (!value.startsWith("/") || value.startsWith("//")) return null;
    if (
      url.origin !== origin ||
      !/^\/(?:api\/)?(?:v1\/)?(?:files|images|assets)\//.test(url.pathname)
    )
      return null;
    return url.href;
  } catch {
    return null;
  }
}

export function safeWidgetRoute(value: unknown): string | null {
  if (
    typeof value !== "string" ||
    !value.startsWith("/") ||
    value.startsWith("//") ||
    value.length > 512 ||
    /[\\\u0000-\u001f]/.test(value)
  )
    return null;
  try {
    if (
      decodeURIComponent(value.split(/[?#]/, 1)[0] || "")
        .split("/")
        .some((segment) => segment === "..")
    )
      return null;
    const url = new URL(value, "https://widget.invalid");
    return url.origin === "https://widget.invalid" &&
      !url.hash &&
      !url.pathname.includes("..")
      ? `${url.pathname}${url.search}`
      : null;
  } catch {
    return null;
  }
}

export function safeWidgetLink(value: unknown): string | null {
  if (
    typeof value !== "string" ||
    value.length > 2048 ||
    /[\\\u0000-\u001f]/.test(value)
  )
    return null;
  try {
    const url = new URL(value);
    const host = url.hostname.toLowerCase();
    if (
      url.protocol !== "https:" ||
      url.username ||
      url.password ||
      url.hash ||
      (url.port && url.port !== "443")
    )
      return null;
    if (
      !/^[a-z0-9.-]+$/.test(host) ||
      !host.includes(".") ||
      /^\d+(?:\.\d+){3}$/.test(host) ||
      /\.(?:local|localhost|internal)$/.test(host)
    )
      return null;
    return url.href;
  } catch {
    return null;
  }
}

export function widgetRows(value: unknown, limit = 100): unknown[] {
  return Array.isArray(value) ? value.slice(0, limit) : [];
}

export function widgetColumns(rows: unknown[]): string[] {
  const first = rows.find(
    (row) => row && typeof row === "object" && !Array.isArray(row),
  );
  return first
    ? Object.keys(first)
        .filter((key) => !key.startsWith("_"))
        .slice(0, 12)
    : ["Value"];
}

export function chartBars(
  rows: unknown[],
): Array<{ label: string; value: number; width: number }> {
  const points = rows
    .slice(0, 32)
    .map((row, index) => {
      if (typeof row === "number")
        return { label: String(index + 1), value: row };
      if (!row || typeof row !== "object" || Array.isArray(row)) return null;
      const item = row as Record<string, unknown>;
      const value = Number(item.value);
      return Number.isFinite(value)
        ? {
            label: widgetText(item.label ?? item.name ?? index + 1).slice(
              0,
              64,
            ),
            value,
          }
        : null;
    })
    .filter(
      (point): point is { label: string; value: number } =>
        point !== null && Number.isFinite(point.value),
    );
  const max = Math.max(1, ...points.map((point) => Math.abs(point.value)));
  return points.map((point) => ({
    ...point,
    width: Math.min(100, (Math.abs(point.value) / max) * 100),
  }));
}
