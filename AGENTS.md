# Working on Rexy

Rexy is a self-hosted proxy router written in Go. It puts any number of upstream proxies, from providers or plain lists, behind one local endpoint. These rules apply to everyone who changes the code, people and AI assistants alike.

## Evaluate before implementing

A request describes a goal. The design behind it may be a first thought whose costs nobody has checked, so check them before you agree, however sure the user sounds.

Before writing code:

- Work out what the user wants to achieve, and why.
- Read the code the request touches and, if you have it, `.local/architecture.md` (design notes kept out of git). Look up the official documentation for the versions in `go.mod`, since APIs change and memory goes stale.
- Follow the effects of the change: databases people already have, the username grammar their clients depend on, stored credentials, captured traffic, and whatever it makes harder to change later.

Compare options before writing code when the request adds a feature or changes the database schema, the username grammar, the adapter interface, a CLI flow or anything about security. Cover:

- The idea as asked, at least one real alternative, and doing less or nothing when that could be enough.
- The pros and cons of each, for people who run rexy and for whoever maintains it.
- What stands in the way today: what blocks the change, what has to change first and which earlier decision it reverses. Name the files or tables, or say there are none.
- Which option you recommend and why. Then wait for the user to decide.

When you disagree, say so first and plainly, with evidence from the code, the documentation or a comparable tool. Don't hide it under praise or bring it up after the work is done. Don't invent objections either: if the idea is good, say so and explain why.

Change your position when you get a new fact or argument. Repetition is not one. Once the user has seen the costs and decided, build it their way and leave the question closed unless something new comes up.

If a decision changes something `.local/architecture.md` describes, update that file too.

Keep this in proportion. A bug fix, a wording change or a small change that follows an existing pattern needs no comparison. When the request is clear and sound, just do it.

## Writing code

These rules apply to every change in every package.

- Follow the established practice for Go and for the libraries in use. Don't ship a workaround when you can reach a correct design; if the current design is in the way, fix the design.
- Match the code around you in naming, file layout, error handling and types.
- Give each unit one job. Keep interfaces small, like `proxy.Dialer` and `proxy.Observer`, and depend on them instead of on concrete types.
- Keep one source for each piece of logic, type, constant and schema. Extract shared code instead of copying it.
- Keep the layers apart: `internal/cli` handles commands and output, `internal/proxy` moves traffic, `internal/store` is the only package that runs SQL, and `pkg/` knows nothing about rexy's own state.
- Keep provider specifics, such as username formats and limits, inside `pkg/adapter`. The grammar, the gateway and capture must work the same for every provider.
- Never edit a migration that has shipped. Add the next numbered file in `internal/store/migrations`.
- Build without CGO, and remember that releases also run on Linux and Windows.

## Security

- Don't log or print passwords, URL paths or URL queries. `rexy flows show` is the exception, because the user asks for the full record.
- Treat everything a client or an upstream sends as untrusted. Strip control characters before it reaches a terminal.
- Capture stays off unless the user turns it on.

## Naming

Before adding a name, look at the names around it and think about what it will hold later.

- Start related names with the same word. The `flows` commands live in `flows.go` and `flows_show.go`, and the provider commands in `provider_*.go`.
- Give each word one meaning. A *provider* is a configured upstream, an *adapter* is the code for one kind of provider, a *flow* is one captured connection and a *label* tells clients apart. The *gateway* is rexy's own listener.
- Name the thing, not its first use. The access event is `Access`, even though a log line is the only thing that uses it today. Don't add columns or layers for uses nobody has planned.
- Give parallel ideas parallel names: `provider list` and `flows list`, `REXY_PROVIDER_PASSWORD` and `REXY_GATEWAY_PASSWORD`.
- Say what a column holds: `_at` for a time, and the unit where there is one, as in `duration_ms` and `req_bytes`. Avoid a bare `type` or `reason` when a row could have two.

## Comments

Most code needs no comment. A comment describes the code a second time, and only the code runs. When the code changes and the comment doesn't, the next reader believes the comment and gets it wrong.

Before writing one, check whether the name, the signature and the next two lines already say it. If they do, leave the comment out. `// Close closes the store.` above `func (s *Store) Close()` only costs the reader time.

Write a comment for what the code can't show:

- a constraint from outside, such as a library quirk, a SQLite behavior or a protocol limit
- why the obvious approach was not used
- an edge case whose handling looks like an accident
- what an exported type or field means, when the name can't carry it

Keep it to one sentence, two at most. If it needs a paragraph, fix the code or put the explanation in the commit message.

Don't:

- restate the next line or narrate the steps
- repeat a value that lives in the code
- mention a symbol, column or file without checking that it exists
- tell the history of a change, which belongs in the commit message
- describe code that was removed or never written
- use an em-dash (`—`); use a comma or a second sentence

## Commits

Use Conventional Commits: `type(scope): title`, with an optional body after a blank line. The release workflow reads them to choose the next version and group the release notes, so the type matters.

- The type is one of `feat`, `fix`, `refactor`, `perf`, `test`, `docs`, `style`, `build`, `ci`, `chore` or `revert`. Mark a breaking change with `!`, as in `feat(grammar)!: rename the sid token`.
- The scope is the package you changed, or several separated by commas: `feat(cli)`, `fix(store, proxy)`. Leave it out for changes outside any package, as in `ci: cache go modules`.
- Keep the title under 50 characters, imperative, with no trailing period. Write it the way you would tell a teammate: `feat(cli): add provider test`.
- Add a body only when the title can't carry the change, for example to explain why, or to note a migration. Wrap it at 72 characters.

Write both the way a person would. Skip openings like "This commit", filler like "various improvements", and em-dashes. A body that only repeats the title is worse than none.
