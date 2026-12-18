# Third-party reuse and license audit

Initial license findings were checked 2026-12-04 against local source trees and available upstream license pages. Dependency use below was updated 2026-12-18 from `go.mod` and `ui/package.json`; this is not a fresh license audit. Recheck licenses at the exact versions used for each release.

| Project | Finding | LMA use |
| --- | --- | --- |
| `jpn-learning` | Local `LICENSE` is empty. | Architecture reference only. Do not copy its source, theme CSS, or UI components until the copyright holder grants reuse under an explicit license. |
| `mserve` | No license file in local repository. | API framework dependency; verify publication/reuse permission before distributing a build. |
| `credentials` | No license file in local repository. | Auth/session dependency; verify publication/reuse permission before distributing a build. |
| `rbac` | No license file in local repository. | Authorization dependency; verify publication/reuse permission before distributing a build. |
| `agentmemory` | No license file found in local repository. | Planned opt-in chat memory SDK/service integration; verify publication/reuse permission before importing its Go package or bundling its code. |
| Cobra 1.10.2 | Apache-2.0 in installed module's `LICENSE.txt`. | Go CLI dependency; retain attribution and license in release notices. |
| pflag | BSD-3-Clause in installed module's `LICENSE`. | Transitive CLI dependency; retain notice in binary release materials. |
| mousetrap | Apache-2.0 in installed module's `LICENSE`. | Transitive CLI dependency; retain notice in release materials. |
| Viper 1.21.0 | MIT in installed module's `LICENSE`. | Server config dependency; retain notice when distributed. |
| Nuxt | [MIT license](https://github.com/nuxt/nuxt/blob/main/LICENSE); `ui/package.json` declares Nuxt 4.3.1 or newer within major version 4. | Active UI dependency; retain notice in releases. |
| Nuxt UI v4 | [MIT license](https://github.com/nuxt/ui/blob/v4/README.md); `ui/package.json` declares Nuxt UI 4.4.0 or newer within major version 4. | Active UI dependency; retain notice in releases. |
| Ollama | External process and HTTP API; not bundled. | Verify license and distribution terms only if bundling Ollama binaries or assets. |
| MCP | LMA implements MCP integration in `internal/mcp` and declares the MCP Apps frontend package in `ui/package.json`. | Review the licenses of actual bundled MCP dependencies and exact versions before release. |

The `jpn-learning` tunnel and theme files were inspected to write the task plan, but no code or CSS from those files is present in LMA. The three DarlingGoose library license gaps and the reference application's empty license remain release gates. An explicit grant from the copyright holder or newly licensed upstream releases will resolve them.

LMA's original source is Apache-2.0; that does not grant rights to differently owned upstream source. See the [Apache license application guide](https://www.apache.org/legal/apply-license.html) for the chosen project license.
