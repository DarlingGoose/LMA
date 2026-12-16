package apiserver

const (
	// Live source and transport limits.
	widgetMaxSourceBytes   = 256 << 10
	widgetMaxEnvelopeBytes = 320 << 10
	widgetMaxHistoryBytes  = 1 << 20

	// Artifact storage.
	widgetArtifactThreshold = 32 << 10

	// Persisted snapshot limits.
	widgetMaxSavedSourceBytes   = 16 << 10
	widgetMaxSavedSnapshotBytes = 32 << 10

	// Error forwarding.
	widgetMaxErrorBodyBytes = 32 << 10

	// Diagnostic previews.
	widgetMaxPreviewBytes         = 16 << 10
	widgetMaxPreviewDepth         = 4
	widgetMaxPreviewItems         = 20
	widgetMaxPreviewFields        = 16
	widgetMaxPreviewStringSize    = 1024
	widgetMaxRefreshResponseBytes = 1 << 20
)
