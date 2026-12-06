package plugins

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

// VerifyCheck represents a single automated pre-publish check on a plugin or skill manifest.
type VerifyCheck struct {
	Name    string `json:"name"`
	Passed  bool   `json:"passed"`
	Message string `json:"message"`
}

// VerifyReport is the structured result of verifying a plugin/skill manifest before publishing.
type VerifyReport struct {
	OK             bool          `json:"ok"`
	Kind           string        `json:"kind,omitempty"`
	ManifestSHA256 string        `json:"manifest_sha256,omitempty"`
	Checks         []VerifyCheck `json:"checks"`
}

var (
	reRawSecretInBody = regexp.MustCompile(`(ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|sk-[A-Za-z0-9_-]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{30,}|-----BEGIN [A-Z ]*PRIVATE KEY-----)`)
	reArgPlaceholder  = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_.-]+)\s*\}\}`)
	disallowedShells  = map[string]bool{
		"sh":             true,
		"bash":           true,
		"zsh":            true,
		"dash":           true,
		"fish":           true,
		"ksh":            true,
		"csh":            true,
		"tcsh":           true,
		"cmd":            true,
		"cmd.exe":        true,
		"powershell":     true,
		"powershell.exe": true,
		"pwsh":           true,
	}
)

// VerifyManifest runs all pre-publish checks (slug, schema, description, secret scan,
// and kind-specific safety/integrity checks) on a plugin or skill YAML manifest.
func VerifyManifest(slug, description, rawYAML string) VerifyReport {
	report := VerifyReport{
		OK:             true,
		ManifestSHA256: ManifestSHA256(rawYAML),
	}
	add := func(name string, passed bool, msg string) {
		report.Checks = append(report.Checks, VerifyCheck{
			Name:    name,
			Passed:  passed,
			Message: msg,
		})
		if !passed {
			report.OK = false
		}
	}

	// 1. Slug validation (when provided)
	cleanSlug := strings.ToLower(strings.TrimSpace(slug))
	if cleanSlug == "" {
		add("Slug format", false, "Slug is required (3-64 lowercase letters, digits, or hyphens)")
	} else if err := ValidateStoreSlug(cleanSlug); err != nil {
		add("Slug format", false, err.Error())
	} else {
		add("Slug format", true, fmt.Sprintf("Valid store slug %q", cleanSlug))
	}

	// 2. YAML syntax & schema validation
	p, parseErr := ParseYAML(rawYAML)
	if parseErr != nil {
		add("YAML schema", false, parseErr.Error())
		return report
	}
	report.Kind = p.Kind
	add("YAML schema", true, fmt.Sprintf("Valid %s manifest (id=%s)", p.Kind, p.ID))

	// 3. Description presence
	effDesc := strings.TrimSpace(description)
	if effDesc == "" {
		effDesc = strings.TrimSpace(p.Description)
	}
	if len(effDesc) < 8 {
		add("Description", false, "Provide a clear description (at least 8 characters)")
	} else {
		add("Description", true, "Description provided")
	}

	// 4. Secret scan (env vars + full YAML body)
	if err := CheckNoEmbeddedSecrets(p); err != nil {
		add("Secret scan", false, err.Error())
	} else if reRawSecretInBody.MatchString(rawYAML) {
		add("Secret scan", false, ErrSecretInManifest.Error())
	} else {
		add("Secret scan", true, "No embedded API tokens or private keys detected")
	}

	// 5. Kind-specific safety & integrity checks
	switch strings.ToLower(strings.TrimSpace(p.Kind)) {
	case "command":
		var issues []string
		for _, t := range p.Tools {
			base := strings.ToLower(filepath.Base(strings.TrimSpace(t.Command)))
			if disallowedShells[base] {
				issues = append(issues, fmt.Sprintf("tool %q invokes shell %q directly; invoke the target binary with typed args instead", t.Name, base))
			}
			for _, arg := range t.Args {
				for _, m := range reArgPlaceholder.FindAllStringSubmatch(arg, -1) {
					paramName := m[1]
					if _, ok := t.Parameters[paramName]; !ok {
						issues = append(issues, fmt.Sprintf("tool %q references undeclared placeholder {{%s}}", t.Name, paramName))
					}
				}
			}
		}
		if len(issues) > 0 {
			add("Command safety", false, strings.Join(issues, "; "))
		} else {
			add("Command safety", true, fmt.Sprintf("%d command tool(s) use direct binary execution with valid parameter bindings", len(p.Tools)))
		}
	case "mcp":
		if p.Transport == "http" {
			u, err := url.Parse(strings.TrimSpace(p.URL))
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				add("MCP transport", false, "HTTP MCP plugin must use a valid http:// or https:// URL")
			} else if u.User != nil {
				add("MCP transport", false, "Do not embed credentials in the MCP URL; use env placeholders instead")
			} else {
				add("MCP transport", true, fmt.Sprintf("Valid HTTP MCP endpoint (%s)", u.Host))
			}
		} else {
			base := strings.ToLower(filepath.Base(strings.TrimSpace(p.Command)))
			if disallowedShells[base] {
				add("MCP transport", false, fmt.Sprintf("MCP stdio command should not invoke shell %q directly", base))
			} else {
				add("MCP transport", true, fmt.Sprintf("Valid stdio MCP command (%s)", base))
			}
		}
	case "skill":
		inst := strings.TrimSpace(p.Instructions)
		if len(inst) < 20 {
			add("Skill instructions", false, "Skill instructions must be at least 20 characters")
		} else {
			add("Skill instructions", true, fmt.Sprintf("Valid skill instructions (%d chars)", len(inst)))
		}
	}

	return report
}
