# WGT-10 — Canvas placement and contextual widget actions

## Goal
Let a user open an authorized widget in Live Canvas, pin it to the right side panel, or keep it inline in chat. Give each host a consistent action bar driven by validated widget capabilities.

## Plan
1. Extend the widget instance contract with allowed placements (`chat`, `canvas`, `side_panel`, `dashboard`), preferred size, and a stable instance reference. Keep existing instances valid and make placement a user choice rather than a plugin permission.
2. Add Open in Canvas, Pin to right side, Return to chat, and dashboard pin controls to the shared widget host. Preserve parameters and connector selection when moving or copying an instance. Reauthorize on each mount and after project changes.
3. Expose a small host action API for registered widget actions. Plugins declare typed action IDs, input schemas, confirmation text and optional current-document bindings; the server checks permission and arguments at invocation. The host owns the buttons and their pending/error states. No arbitrary plugin code or raw host command can be attached to a button.
4. Let a Canvas document supply bounded, explicit context to an authorized action (for example, current source text and language). Snapshot the document at confirmation so an edit after opening the dialog cannot silently change the submitted payload. Use the existing direct sandbox run as the built-in reference action.
5. Persist placement and layout references for reload, with mobile fallback to a slideover. Keep the active document and widget view navigable with keyboard controls and clear focus restoration.
6. Test placement changes, reload, connector revocation, stale definitions, action confirmation, exact document snapshot, and zero model calls for direct controls.

## Acceptance
A user can open one chat widget in Canvas, pin another to the right side, and invoke a permitted action without an inference round trip. A plugin can declare an action button, but cannot grant itself execution rights or bypass confirmation.

## Dependencies
WGT-01 through WGT-04; coordinate dashboard placement with WGT-07.
