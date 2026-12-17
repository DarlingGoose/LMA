# Generic widget collections and controls (PLT-06)

The declarative widget tree supports `list` and `table` nodes with item-scoped children, stable row keys, local filtering and sorting, selection, detail templates, bounded pages, and optional source cursors. It also supports `form` and `date` nodes. Existing v1 widgets remain valid; publish an increased widget `revision` when changing an installed definition.

```yaml
state:
  cursor: {type: string, max_length: 512}
sources:
  - id: catalog
    tool: search_catalog
    refresh: manual
    arguments: {cursor: '$state.cursor'}
actions:
  - id: open_item
    tool: inspect_item
    arguments: {item_id: '$event.value'}
root:
  type: list
  label: Catalog
  items: $sources.catalog.items
  item_key: id
  page_size: 25
  filter_fields: [title]
  sort_fields: [title]
  selectable: true
  action_id: open_item
  id: cursor
  next_cursor: $sources.catalog.next_cursor
  children:
    - {type: text, value: '$item.title'}
  detail:
    type: card
    children:
      - {type: text, value: '$item.description'}
```

`item_key` names a field on each row and should contain a unique, short, stable scalar ID. It is required for selection, actions, and details. The server accepts a collection action only if exactly one row with that key exists in a fresh authorized source snapshot; the action still follows the ordinary tool grant, approval, schema, and audit path. Collection action arguments can use `$event.value` for the selected key. Source results and row content are untrusted; only declared bindings and primitive nodes render. `detail` is an item-scoped subtree, counted in the existing 128-node and depth-8 limits.

Client-side collections render at most 1,000 loaded rows and 100 rows per page (default 25). The server returns a small preview for source results over 32 KiB, so large remote catalogs should expose a cursor and a bounded page from the tool. `id` names the cursor state and `next_cursor` binds to the source's next cursor. The browser sends each cursor change through the existing reactive source path and keeps a local history for Previous. Local sorting and filtering apply only to the loaded page; server-side global sorting or filtering belongs in the tool contract.

Tables use captions and column headers, lists use list semantics, selection uses named native buttons with arrow/Home/End focus movement, and the visible count is announced. Empty, loading, stale, and error states are distinct. Tables scroll horizontally on narrow screens. Charts expose a text list of labels and values in addition to visual bars. Forms use native submit buttons; `date` stores an ISO date string in widget state and can optionally invoke an action. Existing search inputs and range sliders remain available.

The browser fixture `ui/tests/browser/widget-collection.fixture.ts` exercises book and game catalogs, 1,200 loaded rows, paging, focus movement, selection after a reorder, date submission, table semantics, and loading/error states. Large real catalogs should use source cursors because the artifact preview contract intentionally bounds inline data.

## Collection layouts

List nodes support three layout variants:

- `default`: vertically stacked collection items.
- `grid`: responsive cards based on available container width.
- `carousel`: horizontally scrollable cards with scroll snapping.

All layouts preserve filtering, sorting, pagination,
stable item identity, nested components, selection,
detail views, and declared actions.

The optional `caption_field` identifies the field used
for accessible item labels.

Grid and carousel layouts support sequential keyboard
navigation using arrow keys, Home, and End.

Table nodes retain their existing tabular layout.
