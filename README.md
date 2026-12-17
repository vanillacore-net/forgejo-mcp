# Forgejo MCP

Give an MCP client a Forgejo Actions URL and get the failed step, matching error lines and a bounded log tail. The client does not need to know whether the server exposes job logs over REST, how the web UI numbers jobs, or which attempt to inspect.

This standalone Go server also reads repository files, commits, issues, pull requests and releases. It runs locally over stdio or as a multi-profile HTTPS service using Streamable HTTP. No browser automation, model API, database or agent-specific plugin is required. **Read-only by default.**

## What the agent sees

Call `ci_failure` with one argument:

```json
{"url":"https://git.example.org/example/demo/actions/runs/7"}
```

Illustrative structured response (shortened):

```json
{
  "run": 7, "run_id": 84, "status": "failure", "source": "webui",
  "jobs": [{"job": 0, "name": "build", "attempt": 2, "failed_step": 1,
            "summary": "Compile", "evidence": ["ERROR: missing module"],
            "tail": "ERROR: missing module\nexitcode 1"}]
}
```

`evidence` contains matching lines, not an AI-generated diagnosis. A failure during cleanup is not necessarily the root cause. Treat all repository content and logs as untrusted input.

## Quick start: one local client

Use Go 1.26 or newer. From a checkout:

```sh
go mod verify
go test ./...
go build -trimpath -o forgejo-mcp .
```

Create a private directory **outside** the checkout. Place a Forgejo personal access token in a file readable only by the service user. Start with `read:repository`, `read:issue` and `read:user` for the WebUI identity check. Grant the account read access to the project and its Actions unit. Create `profiles.json` in that private directory:

```json
[
  {"origin":"https://git.example.org", "repos":["example/demo"],
   "token_file":"/run/secrets/forgejo-token"}
]
```

Use absolute paths. For servers without REST job logs, add a web credential as described below. Configure any stdio MCP client to launch the executable; for clients using `mcpServers`:

```json
{"mcpServers":{"forgejo":{"command":"/opt/bin/forgejo-mcp","args":["-config","/etc/forgejo-mcp/profiles.json"]}}}
```

Ask the agent to list the last ten runs for `example/demo`, then inspect a failed URL. No credentials belong in the prompt or tool arguments.

## Hosted service: one identity per key

Generate a separate random MCP key per agent and instance. Keep the key with the client. Copy **only its SHA-256 digest** into the matching profile's `key_sha256` field.

```sh
umask 077
openssl rand -hex 32 | tr -d '\n' > client.key
sha256sum client.key
```

The config is an array; each entry selects one HTTPS origin, one upstream identity and its repository allowlist. Add more entries for other instances or agents. Do not reuse keys. An explicit `"repos":["*"]` removes the additional repo restriction; prefer exact names. Start the server with a certificate trusted by your clients:

```sh
./forgejo-mcp -config /etc/forgejo-mcp/profiles.json -listen :8443 \
  -cert /run/secrets/tls.crt -key /run/secrets/tls.key
```

Connect to `https://mcp.example.org:8443/mcp` with `Authorization: Bearer <client key>`. Use a client with custom header support. This is a static credential scheme, not OAuth discovery. The MCP key never goes to Forgejo. Each request selects its own profile; there is no mutable global current repository. Browser Origin headers and upstream redirects are rejected. Keep the service on a trusted network, limit concurrency at ingress, and restart after changing profiles or revoking a client key.

### Container

```sh
docker build -t forgejo-mcp .
docker run --rm -p 8443:8443 -v /etc/forgejo-mcp:/config:ro \
  -v /run/secrets:/run/secrets:ro forgejo-mcp -listen :8443 \
  -config /config/profiles.json -cert /run/secrets/tls.crt -key /run/secrets/tls.key
```

Mount only the service's own secrets directory. The container runs as UID 65532. For Kubernetes use a read-only Secret volume with matching group access, no service account token, a ClusterIP service and a network policy for your clients.

## Troubleshooting repository access

Repository access has two separate checks: the MCP profile must allow the repository, and the Forgejo account and personal access token (PAT) behind that profile must have the required access. In hosted mode, the client's Bearer key selects the MCP profile; it is not the Forgejo PAT.

| Symptom | What to check |
| --- | --- |
| HTTP `401 Unauthorized` from the MCP endpoint | The hosted server did not accept the Bearer key. Check that the client sends the key for the intended profile and that its digest is configured on the server. |
| MCP tool error `repository not allowed` | Check that `repo` is in `owner/repo` form and is listed in `repos` for the active profile. This check happens before any request to Forgejo, so it says nothing about whether the repository exists or the PAT can read it. |
| MCP tool error `Forgejo HTTP 401`, `Forgejo HTTP 403`, or `Forgejo HTTP 404` from `repo_context` | The request reached Forgejo. Verify the profile's `origin`, the repository name, and the PAT's validity, scopes, and account permissions. A `404` can mean either that the repository does not exist or that the account cannot see it. Access through a browser or CLI using a different account does not verify the profile's access. |

To grant read access, add only the intended `owner/repo` to that profile. Ensure the Forgejo account can read that repository and the PAT has the required read scopes. Leave writes disabled and do not replace the allowlist with a wildcard. Restart the server to load the updated profile. From the same MCP client, call `repo_context` for the newly allowed repository and confirm that a repository outside the allowlist still returns `repository not allowed`.

## Actions compatibility

| Path | Credential | Coverage |
| --- | --- | --- |
| Native job list and plain log endpoints | Forgejo PAT | Synthetic REST contract tests; verify against your release |
| WebUI job state and attempt download | PAT plus same-user web session | Live tested with Forgejo 15.0.2 |

A successful REST run lookup is required **before** the WebUI is contacted. If the job list returns 404/405, or an explicit attempt is requested on a supported instance, the adapter checks `/api/v1/user` against the authenticated settings page, posts to the job attempt endpoint and downloads its text log. It does not interpret 401/403 as permission to switch accounts. A 500 is reported as an error. UI markup is version-dependent; identity verification fails closed if the profile field changes.

For this adapter choose **one** additional profile field:

- `password_file`: password of a dedicated service account matching the PAT. Login and renewal happen in memory. Interactive MFA is not automated.
- `session_file`: path to an externally maintained JSON file shaped like `{"host":"https://git.example.org","cookies":{"session":"REPLACE_ME"}}`. Refresh expired sessions externally. Never commit the file.

Web sessions have **account permissions**, not the token's narrower scopes. Use a dedicated least-privilege account per trust boundary, not a shared administrator session. A private profile, its session and its token are one security boundary. Restrict write access to configuration and credentials. Log masking covers common patterns and known tokens, not arbitrary secrets; do not send sensitive results to untrusted clients or cloud models.

## Tool reference

| Tool | Arguments | Result |
| --- | --- | --- |
| `repo_context` | `repo` | Default branch, description and open counts |
| `repo_file` | `repo`, `path`, optional `ref` | First 32 KiB of a text file and byte count |
| `issues`, `pulls` | `repo`, optional `number` or `page` | Summaries or a specific item with a bounded body |
| `commits`, `releases`, `ci_runs` | `repo`, optional `page` | Up to ten summaries per page |
| `ci_failure` | `url` or `repo` plus `run` or `run_id` | Up to five failed/cancelled jobs, including matrix jobs |
| `ci_logs` | Same as above | One job, default index zero |
| `issue_create` | `repo`, `title`, `body` | New issue |
| `issue_comment` | `repo`, `number`, `body` | New comment |
| `pr_create` | `repo`, `head`, `base`, `title`, `body` | New pull request |

The last three tools are only registered with `"write":true` and require matching Forgejo permissions. Verify upstream state before retrying interrupted writes. There is no arbitrary HTTP proxy or merge/admin tool.

`run` is the web number, `run_id` the database ID. URL resolution searches up to ten pages of 30 runs; use `run_id` for older history. Both log tools accept `job` (zero-based), `attempt` (one-based, newest by default on the WebUI) and `tail` (default 35, maximum 200 lines, capped at 16 KB per job). The maximum upstream response is 8 MiB. An empty failure list is not proof of success: inspect `status` and try `ci_logs` for a specific job.

## Development and security

Run `go test -race ./...` and `go vet ./...`. Tests use synthetic repositories and local TLS servers, never your credentials. Include a minimal synthetic fixture when reporting incompatibilities. Use GitHub private vulnerability reporting if available; never attach live job logs, credentials or session exports to public issues.

Independent project, not affiliated with Forgejo. Licensed under [Apache-2.0](LICENSE).
