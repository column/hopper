# Writing a plan's tickets

The ticket template and API field spec from henry's plan step, as fields of the file `hopper plan file` reads. `hopper plan file --help` prints the file's format. Its coder starts from the ticket and its parent alone, so each ticket carries everything they need.

## The template

```yaml
- id: deactivate            # its name in the plan: letters, digits and dashes
  title: Implement POST /cards/{id}/deactivate
  repo: column              # when it isn't the file's repo
  blocked_by: [migration]   # ids in this file, or tickets already in Linear
  description: |
    What this ticket accomplishes: the capability it adds.
    After it lands, we can: ...
  context: |
    Background: why this matters.
    The decisions it rests on, by number: "per D-3, X rather than Y, because Z".
  acceptance_criteria:
    - A testable criterion: what can be shown
    - The tests that cover it, named specifically
    - How to check it works end to end
  api_fields: ...           # only for a ticket that adds or changes an API response type
  approach: |
    How to build it: the patterns to follow, and existing code to copy.
    Key decisions from the design, and code snippets where they help.
  files:
    - {path: path/to/file.go, change: what changes}
    - {path: path/to/new_file.go, change: new, and its purpose}
  hold: true                # optional: file it, but leave it in Backlog
  start_after: 2026-12-20 09:00   # optional: Backlog until then (or 3d from the first filing), then Todo
  look: true                # optional: Ben looks at it on its dev server before it ships
```

`hopper plan file` writes `context`, `acceptance_criteria`, `api_fields`, `approach` and `files` into the Linear description as sections, after the `description`.

`look: true` is for a ticket whose result Ben should see running, such as a UI or an internal app. Its task has before_pr on, whether it was filed by a plan or with `hopper plan file`, though a plan's other tickets ship without a card. When the agent review approves, hopper asks the coder to start the dev server and `hopper link http://localhost:<port>` it, and only once the linked port answers does it raise Ben's look card ("Look before it ships") with the link. Auto mode never answers that card. Its description gets a Look section saying so.

The file has a `name`, such as `widgets`, which stays the same every time you file it. The description's last line, `hopper plan ticket: <name>/<id>`, is how filing again recognises the ticket, in any state and whatever its title. Another plan under the same parent has another name, so its ticket IDs can repeat this one's without clashing. Leave that line alone, as the last line, when you edit the ticket in Linear.

## API fields

**Any ticket that adds or changes an API response type lists every field.** "All the required fields" makes the coder guess, and the guess gets reworked.

1. **List every field** by name, type and whether it's required, with notes for enums and nullables.
2. **Cite the design.** If the design settled the fields, copy them and set `decision_ref` to that decision.
3. **If the design didn't settle them, do it now:**
   - Read the parent resource's API response type.
   - Apply its conventions: inherit the parent's IDs, expose `created_at` but not `updated_at`, leave internal fields out.
4. **List what is left out.** Put every field of the internal model that the API does not expose under `not_exposed`, with the reason, so the coder doesn't add it.

```yaml
api_fields:
  decision_ref: D-5
  fields:
    - {name: id, type: id.CardToken, required: true, notes: Primary identifier}
    - {name: card_id, type: id.Card, required: true, notes: Parent card}
    - {name: status, type: string, required: true, notes: "Enum: active, suspended, inactive"}
    - {name: device_name, type: "*string", required: false, notes: Nullable; may not be available}
    - {name: created_at, type: time.Time, required: true}
  not_exposed:
    - {field: platform_id, reason: internal, not customer-facing}
    - {field: updated_at, reason: "Card API convention: only created_at is exposed"}
```
