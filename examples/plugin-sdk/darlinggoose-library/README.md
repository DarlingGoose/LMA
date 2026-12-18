# DarlingGoose Library for LMA

This package connects LMA to `https://lib-api.darlinggoose.com/mcp`. It exposes the library MCP tools in chat and includes three widgets: book details with an authorized cover and a link to the library reader, video details with the watch URL, and import job status.

The plugin uses per-caller OAuth with a registered public LMA client. Each person signs in to their own library account, reviews the requested `library.read` and `jobs.create` permissions, and can revoke the connection later. Deploy the MNManager MCP OAuth backend before enabling this package on a connector.

Install with `lma plugin install examples/plugin-sdk/darlinggoose-library`, then enable the plugin on the connector if needed. In LMA Settings → Integrations, choose the DarlingGoose Library OAuth connection. LMA's `POST /v1/integrations/oauth/start` discovers the library authorization endpoints from the resource URL in the manifest.

Validate locally with `lma plugin validate`, `lma plugin test`, and `lma plugin preview` using this package directory. Fixtures contain sample data only; they do not contact a live account. Widget parameters require an exact book, video, or job ID. Job status refreshes every 30 seconds.
