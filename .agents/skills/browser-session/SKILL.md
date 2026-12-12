---
name: browser-session
description: Browse the web from another country or region in a disposable Chromium whose traffic exits through a Linode there (the browser-sessions MCP server). Use when asked to open, check or screenshot a site as seen from somewhere else (another country, a datacenter IP, a region-locked page), to find what IP or location a site sees, for a throwaway browser that keeps nothing but its downloads, or to download files (gigabytes included) through such a browser.
---

# Browser sessions

The browser-sessions MCP server (`packages/browser-sessions`, deployed as
`k8s/manifests/mcp-browser`, ait epic nix-8nhR0) gives you browsers whose
traffic leaves the internet from a Linode in a region you choose.

A **session** is two throwaway machines that live and die together:
- a Linode Nanode in the chosen region, which is the only way out;
- an Incus VM on lydia with XFCE and Chromium.

When the session ends, both are deleted. Only the browser's downloads are
kept (Chromium's and Playwright's both land in `/home/claude/Downloads`):
they go to `s3://browser-downloads/<session id>/` on
`https://rgw.home.garvey.sh` (the user's LAN) within a minute, for 30 days;
`end_session` says where. Let a download finish before ending the session.
No cookies or logins are kept.

## Reaching the tools

| Client | How the tools appear |
|---|---|
| pi | MCP server `browser`, tools `mcp__browser__<tool>`. They are deferred: load them with `tool_search` (for example "browser session start", "browser navigate snapshot"). |
| claude.ai, and Claude Code through it | The claude.ai connector for `https://mcp.home.garvey.sh/browser/mcp`. |

The first time in pi, the user signs in once with `pi mcp login browser` (an
Authelia login in the browser). If tool calls fail with a sign-in or 401
error, ask the user to run that; you cannot do the login for them.

## Workflow

1. `list_regions` gives the region ids, such as `de-fra-2`, `jp-tyo-3`,
   `gb-lon` and `us-ord`.
2. `start_session(region)` takes 1 to 3 minutes. It waits up to 50 s and may
   return `state: "starting"`. Then call `wait_session(id)`, again each time it
   returns still starting, until the state is `ready` (each call waits up to
   50 s and returns as soon as the session is ready). Do not end a starting
   session or start another because it is slow. Keep the `id`.
3. Drive the browser. Every browser tool takes `session: <id>`.
   - Web pages: use the Playwright tools. Start with `browser_navigate`, then
     `browser_snapshot` (the accessibility tree, with refs), then
     `browser_click` / `browser_type` / `browser_fill_form` with those refs.
     `browser_evaluate` with `() => document.body.innerText` is the quickest
     way to read a page's text.
   - Anything outside the page (native dialogs, the desktop): use the
     computer-use tools, `screenshot`, `left_click` and so on. They take
     pixel coordinates on a 1280x800 screen, and each action returns a
     screenshot.
4. Call `end_session(id)` as soon as you are done.

To check where a session exits, open `https://ipinfo.io/json` or
`https://1.1.1.1/cdn-cgi/trace` (`loc=` and `colo=`).

## Rules

- **Each session costs money while it runs**: about $0.0075 an hour for the
  Linode. Start one only when the task needs it, reuse it for the whole
  task, and end it. Before finishing your turn, call `list_sessions` and end
  any session you started. A forgotten session ends by itself after 30
  minutes without a tool call (`ends_if_idle_until`).
- There are at most 10 sessions at once, shared by every client, and fewer
  when lydia is short of memory or disk: `start_session` then refuses with
  the figures and starts nothing. If it refuses, list the sessions and end
  only the ones you started.
- Do not sign in to accounts, buy anything or submit forms with personal
  data unless the user asked for exactly that.
- The browser's IPv4 traffic goes only through the tunnel; the VM has no
  other way out. A site that needs IPv6 will not load.

## When something is wrong

- `start_session` fails with an error: the server deletes both machines
  itself. Retry once, possibly in another region, then report the error.
- A browser tool fails with "still starting": it already waited 50 s for the
  session; call `wait_session`, then the tool again. With "no session": it
  has ended (idle, or by hand), so start a new one.
- To watch the session, or to let the user take over, open its VM in the
  Incus web UI: `https://incus.home.garvey.sh:8443`, project
  `browser-sessions`, VM `bs-<id>`, console.
- Deployment, secrets and costs are covered in
  `k8s/manifests/mcp-browser/README.md`.
