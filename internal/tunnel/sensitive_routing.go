package tunnel

func validateSensitiveRoute(
	rec ConnectorRecord,
	req RouteRequest,
) error {
	required := req.Envelope.RequiredSensitiveExecutionVersion

	if required == 0 {
		return nil
	}

	if req.StreamType != StreamMCPCall ||
		req.Envelope.Method != "tools/call" ||
		required != SensitiveExecutionVersion ||
		!rec.Capabilities.MCP.SupportsSensitiveExecution() {
		return &TunnelError{
			Code: ErrCodeForbidden,
			Message: "connector does not support the required " +
				"sensitive execution protocol",
		}
	}

	return nil
}
