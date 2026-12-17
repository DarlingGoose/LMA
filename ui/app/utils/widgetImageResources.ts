import { widgetImageQueue } from "./widgetImageQueue";

type Resource = { url: string; mime: string };
type Entry = {
  controller: AbortController;
  promise: Promise<Resource>;
  resource?: Resource;
  references: number;
};

// Entries exist only while a mounted image holds a lease. This avoids a
// persistent cross-user cache of private media.
const entries = new Map<string, Entry>();

export function acquireWidgetImage(
  identity: string,
  load: (signal: AbortSignal) => Promise<Resource>,
): { promise: Promise<Resource>; release: () => void } {
  let entry = entries.get(identity);
  if (!entry) {
    const controller = new AbortController();
    entry = { controller, references: 0, promise: Promise.resolve({ url: "", mime: "" }) };
    const current = entry;
    current.promise = widgetImageQueue.run(() => load(controller.signal), controller.signal)
      .then(resource => {
        current.resource = resource;
        if (current.references === 0) URL.revokeObjectURL(resource.url);
        return resource;
      });
    entries.set(identity, current);
  }
  entry.references++;
  const held = entry;
  let released = false;
  const release = () => {
    if (released) return;
    released = true;
    held.references--;
    if (held.references === 0) {
      entries.delete(identity);
      held.controller.abort();
      if (held.resource) URL.revokeObjectURL(held.resource.url);
    }
  };
  return { promise: held.promise, release };
}
