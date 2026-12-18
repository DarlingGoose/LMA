# Widget layout plan — Overview, dashboards, Canvas, and pinned widgets

## Goal

Make widget placement feel like arranging apps on a phone: enter layout mode, drag a tile to reorder it, and resize it with visible handles. Use the same interaction model on Overview, named dashboards, the widget Canvas, and pinned widgets. Keep widget data, playback, local inputs, and selection alive while a tile moves or changes size.

This work follows the R08 production gate. Real book covers, video playback, refresh stability, and resource request counts must be verified against the deployed stack before the new layout is released.

## Baseline before the layout implementation

- Overview and named dashboards stored ordered `widgets` arrays. Each item had a stable `instance_id` and a `compact | normal | wide` size. They rendered a fixed two-column CSS grid and used arrow buttons for reorder.
- Overview's Devices, Workspaces, Configuration, and Recent Conversations cards sat in a separate fixed grid. They needed stable built-in tile IDs to become movable.
- Canvas stored one widget ID; the pinned panel stored up to eight ordered widget IDs. Both layouts were browser-local and project scoped. Desktop and mobile used separate widget markup, so a view transition could remount a player.
- The dashboard API validates widget ownership, revision, parameters, mode, and snapshots. Layout changes must preserve those checks and never accept browser-supplied source data.

## Interaction design

1. A visible **Arrange** control enters layout mode. Desktop users drag a tile by its header handle; touch users long-press the handle, then drag. Normal taps, scrolling, text selection, media controls, and form inputs continue to work outside the handle.
2. A placeholder shows the drop position. Other tiles move out of the way in a predictable row-major order. Dropping commits one layout change. Escape, pointer cancel, or leaving the surface restores the prior layout.
3. Resize handles offer a small set of allowed spans. Show the target size while dragging; commit on release. Keep a size menu and Move earlier/later controls for keyboard, screen-reader, and precise use.
4. A narrow phone layout uses a single column with reorder and height choices. Wider containers use a packed grid. A tile cannot be made narrower than its widget's usable minimum. Video tiles preserve a useful player aspect ratio without changing playback state.
5. Canvas becomes a multi-tile workspace: the current document remains an independent tile, and widgets can be added, reordered, resized, and removed. The pinned panel gains the same handles within its narrower column. Moving a tile between surfaces retains its instance and preferred size when permitted; copying creates a new instance as today.
6. Layout mode is local to the surface and exits after Save or Cancel. A visible Reset layout action restores default positions without deleting widgets or their settings. Removal stays a separate explicit action.

## Shared layout model

- Build one `WidgetTileGrid` and one tile toolbar used by Overview, named dashboards, Canvas, and pinned panels. Pass the surface's width and allowed tile kinds to the same placement engine. Keep a single `WidgetsWidgetInstance` per tile, keyed by `instance_id`; move DOM nodes with stable keys rather than recreating the host.
- Store a versioned layout with a tile ID, order, and bounded grid spans for each responsive class. Use container width to choose the class. The layout engine clamps spans, resolves collisions deterministically, and preserves reading order. Widget identity and data remain in the existing block; layout carries geometry only.
- Give Overview's built-in cards reserved IDs such as `system:devices`. They may move and resize, but cannot be transferred to a named dashboard or treated as plugin widgets. Keep a sensible default arrangement for accounts without a saved layout.
- Maintain separate geometry for each surface because a wide dashboard, Canvas, and a narrow pinned panel have different constraints. Carry a reasonable size preference when transferring a widget, then fit it to the destination grid.
- Persist dashboard geometry with the owner/project dashboard record. Add an owner/project workspace layout record for Canvas and pinned tiles; migrate the current `lma-widget-layout:v1:<project>` browser entry on first authenticated load. Keep legacy `widgets` order and size readable and preserve existing instance IDs, parameters, snapshots, and dashboard membership.
- Version writes and detect stale saves, so two tabs cannot silently overwrite each other's arrangement. During rollout, an older client that saves a dashboard must not erase geometry it does not understand. Validate unique tile IDs, bounded coordinates and spans, known built-in IDs, ownership, and total payload size on the API.

## Delivery sequence

1. **Contract and migration:** define the versioned tile geometry, server validation, conflict response, legacy mapping, and Canvas/pinned migration. Add round-trip and upgrade tests before changing rendering.
2. **Shared renderer:** extract the common tile and layout engine. First render existing layouts through it without drag support; verify stable widget instances, media playback, images, inputs, and refresh behavior.
3. **Overview and named dashboards:** add drag, resize, keyboard controls, save/cancel, and built-in Overview cards. Keep the current add/remove/parameter flows available.
4. **Canvas and pinned widgets:** adopt the same grid and controls, allow multiple Canvas widgets, preserve the document tile, and migrate local placement. Replace duplicate desktop/mobile widget markup with one persistent mounted host per tile.
5. **Production rollout:** deploy the API contract before the frontend, migrate existing layouts without losing widgets, then verify real dashboards and media on desktop and phone-sized screens.

## Implementation status

- The shared `WidgetTileGrid` is wired into Overview, named dashboards, Canvas, and the pinned panel. It supports pointer drag, touch long press, keyboard reorder, and bounded width and height controls. The Overview built-in cards have reserved tile IDs.
- Dashboard layouts store height and Overview tile order in the existing dashboard record. Named and Overview dashboard saves include revision checks. Older clients preserve the new height and built-in tile fields when they omit them.
- Canvas accepts multiple widgets. Canvas and pinned placements use a versioned browser layout with migration from the previous single-widget format. They now also sync through an owner/project workspace layout API with revision checks and a local fallback. An unsynced local layout remains available and requires an explicit Sync action before replacing a different server layout. The responsive chat view keeps one mounted widget surface instead of switching between duplicate desktop and mobile markup.
- Remaining before release: explicit Save/Cancel and Reset controls, container-aware width layouts, real media continuity and private resource count checks, two-tab browser coverage, and deployed production verification. These are open work, not release claims.

## Acceptance checks

- Drag and keyboard reorder produce the same saved order after reload; resizing is stable across responsive widths and does not overlap or hide tiles.
- Existing Overview and named-dashboard widgets, including their IDs, settings, snapshots, and pins, survive upgrade and downgrade-compatible reads.
- Canvas can hold and arrange more than one widget; the pinned panel can reorder and resize its existing widgets. The document editor retains unsaved local input while tiles move.
- Reorder and resize do not remount a widget, restart video, lose selection or scroll position, or reload unchanged private images. Six unchanged visible images cause no additional resource requests during repeated layout edits.
- Touch dragging does not hijack page scrolling or media controls. Keyboard and assistive-technology users can perform every placement action without dragging.
- Two-tab conflicts, failed saves, disconnected widgets, authorization changes, and project switches leave a usable, authorized layout with clear recovery controls.
- Browser tests cover mouse, touch, keyboard, resize, persistence, media continuity, resource counts, and Canvas/pinned migration; API tests cover validation and concurrent saves. Run the R08 production media smoke checks again before release.
