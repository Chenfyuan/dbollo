# AI configuration: prompts and model routes

**English** · [简体中文](AI-CONFIG.md)

2.0 adds two namespace formats for configuration that models read:

- **`prompt`**: each key is one prompt template that can use `{{variables}}`.
- **`model-route`**: a JSON document with the model to use, its parameters, timeout, fallback models and allowed tools.

They have drafts, diffs, gray releases, approval, freezes, release windows, rollback to any version, secret encryption, export/import and audit like every other namespace. On top of that, publishing runs checks for AI configuration: every variable a prompt uses must be declared, and model parameters must be in range. A namespace that fails these checks cannot be published, the same as one that fails its JSON Schema.

## Contents

- [Creating one](#creating-one)
- [prompt](#prompt)
- [model-route](#model-route)
- [Reading them in an application](#reading-them-in-an-application)
- [Release tags](#release-tags)
- [Model API key expiry reminders](#model-api-key-expiry-reminders)
- [Public namespaces and associations](#public-namespaces-and-associations)
- [API](#api)
- [Upgrading and limits](#upgrading-and-limits)

## Creating one

On the app page click "Namespace" and pick `prompt` or `model-route` under "AI configuration". Or use the API:

```bash
curl -X POST http://localhost:8080/api/apps/ai-assistant/namespaces \
  -H 'Authorization: Bearer <openapi token>' -H 'Content-Type: application/json' \
  -d '{"name":"prompts","format":"prompt","description":"support prompts"}'
```

The format cannot change after the namespace is created.

## prompt

### Templates

Each key holds one template; keys follow the properties rules (letters, digits and `_ . - : [ ] / @`). A template references a variable with `{{name}}` and a field of an object variable with `{{order.id}}`. Spaces inside the braces are allowed.

```text
Order {{order.id}} is {{ order.status }} and should arrive by {{order.eta}}.
```

- A variable name has letters, digits and `_`, and does not start with a digit.
- Only a matching `{{` and `}}` pair is a placeholder. A lone `{`, `}` or `}}` is plain text, so templates can contain JSON examples.
- A `{{` without a closing `}}`, or something other than a variable name inside the braces, is a syntax error; the message gives the line number.

Dbollo checks and delivers the template text. It does not fill in variables: the application does that with whatever template engine it likes.

### Declaring variables

Variables are declared under "Variables" in the namespace settings (the field that holds the JSON Schema for other formats). Use the top-level `properties` of a JSON Schema, one field per variable:

```json
{
  "type": "object",
  "properties": {
    "userName": { "type": "string", "description": "how to address the user" },
    "order":    { "type": "object", "description": "the order; use {{order.id}}" }
  }
}
```

- A template that uses an undeclared variable cannot be published. The message names the key and the missing variables.
- `{{order.id}}` only requires `order` to be declared; fields inside it are not checked.
- With no declaration, any template that uses a variable cannot be published; templates without variables are fine.
- Only the variable names are read. `type` and `description` are for your colleagues: variable values only exist at run time, so they are not checked.

### Secret templates

Like properties items, a single template can be marked secret: it is stored encrypted, hidden in the console, and only sent to clients with a client token.

### Diffs

Multi-line values are diffed line by line: only changed lines are marked, and unchanged lines far from a change fold into `⋯`. This applies to every format.

## model-route

The body is a JSON object, checked against a built-in schema before publishing:

| Field | Rule | Notes |
|-------|------|-------|
| `model` | required, non-empty string | the main model |
| `provider` | non-empty string | optional |
| `temperature` | number from 0 to 2 | |
| `topP` | number from 0 to 1 | |
| `maxTokens` | positive integer | |
| `timeoutMs` | positive integer | milliseconds |
| `fallbackModels` | list of distinct non-empty strings, not containing `model` | tried in order when the main model fails |
| `tools` | list of distinct non-empty strings | tools the model may call (allow list) |

Other fields are allowed, for example `region` or `promptCache`.

```json
{
  "model": "large-model-v2",
  "temperature": 0.3,
  "maxTokens": 2048,
  "timeoutMs": 30000,
  "fallbackModels": ["small-model-v1"],
  "tools": ["order_lookup", "faq_search"]
}
```

The namespace settings can add your own JSON Schema, checked after the built-in one. For example, to allow two models and cap the tokens:

```json
{
  "properties": {
    "model": { "enum": ["large-model-v2", "small-model-v1"] },
    "maxTokens": { "maximum": 4096 }
  }
}
```

## Reading them in an application

No SDK upgrade is needed.

| Format | How to read it |
|--------|----------------|
| `prompt` | by key, like properties: Go `client.Get("prompts", "order.summary")`, Java `getProperty("prompts", "order.summary")`, Node `get("prompts", "order.summary")`, Python `get("prompts", "order.summary")` |
| `model-route` | read the text and parse it as JSON: Go `client.Content("route")`, Java / Node `getContent("route")`, Python `get_content("route")` |

Notes:

- `getContent` in the Node, Python and Java SDKs returns nothing for a `prompt` namespace; read templates by key.
- `getDocument` / `get_document` in the Node and Python SDKs only accept json and yaml and raise an error for `model-route`; use `getContent` and parse it.
- `flatten`, `as_dict` and the Spring property source only expand properties, json and yaml, so these two formats are not in the merged property map.
- From the client API, `format` in `/v1/configs/...` is `prompt` or `model-route`; `/raw` returns `application/json` for `model-route` and properties text for `prompt`.

## Release tags

Releases can carry tags such as `stable` or `canary`, and clients can ask for a tag. Tags work for every format, not only AI configuration.

- In the release history, click "Tag" on a version. If the tag already exists it moves from its old release.
- A tag name has lowercase letters, digits, `_` and `-`, starts with a letter, and is at most 32 characters.
- A client that asks for a tag gets the release behind it and **ignores gray releases**. A client without a tag, or asking for a tag this namespace does not have, gets the normal release (gray rules apply).
- Moving a tag back to an older release pushes that release to every client following the tag: that is a rollback by tag.
- Moving a tag follows release windows and freezes like a release (owners can override in an emergency). Editors and up can move and delete tags; **in namespaces that require approval only owners can**, since moving a tag does not go through a change request.
- Every move is audited (`release.tag`, `release.untag`) and sends a `release.tag` webhook whose `message` is the tag name.
- A cluster with nothing published reads the default cluster, tags included.

Setting a tag in the SDKs (one tag per client, for all its namespaces):

| SDK | How |
|-----|-----|
| Go | `dbollo.Options{..., Tag: "stable"}` |
| Java | `DbolloOptions.builder()....tag("stable")`; Spring Boot: `dbollo.tag=stable` |
| Node | `DbolloClient.start({ ..., tag: 'stable' })` |
| Python | `ClientOptions(..., tag="stable")` |
| HTTP | add `?tag=stable` to fetch, long polling and SSE; an invalid tag name is ignored |

The `tag` field of a returned configuration names the tag that picked the release.

API: `GET .../namespaces/{ns}/tags` lists tags, `PUT .../tags/{tag}` (body `{"releaseId": 12, "comment": "..."}`) creates or moves one, `DELETE .../tags/{tag}` removes it.

Limit: export and import carry only the current release, not the history, so tags are not exported; set them again after an import.

## Model API key expiry reminders

Model API keys are stored as **secret items** as before: encrypted, masked in the console, audited when viewed, and only sent to clients with a client token. 2.0 adds expiry and rotation records:

- When editing a secret item you can set an expiry date and how many days ahead to remind (default 14). Only secret items can have an expiry.
- The item list shows "expires in N days" under the key, amber inside the reminder window and red once expired.
- The overview page lists every secret that is expiring or expired in the apps you can see, linking to its namespace.
- A `secret.expiring` webhook goes out once when a secret enters its reminder window and `secret.expired` once when it expires. The payload has `key` and `message`, **never the value**. With several replicas the leader sends them, once per stage; setting a new expiry starts over.
- Every write of a new value is recorded as a rotation (time and who); hover the expiry tag to see it. Saving without changing the value is not a rotation.
- Deleting the item, or making it non-secret, removes its expiry record.

API: `PUT .../namespaces/{ns}/items/{key}/expiry` (body `{"expiresAt": "2027-01-31", "remindDays": 14}`; an empty `expiresAt` clears it), and `GET /api/secrets/expiring` lists expiring and expired secrets.

Expiry records belong to draft items and do not travel with releases: rollback and export/import do not carry them, so set them again after an import.

## Public namespaces and associations

Both formats can be public namespaces that other apps associate with:

- `prompt`: overrides per key, like properties. An associated app's templates can use variables declared on either side.
- `model-route`: merged deeply like JSON (objects merge field by field, arrays are replaced). The merged result must pass the built-in schema and the public namespace's schema.

## API

No new endpoints; the existing ones accept the new formats:

- Create a namespace: `POST /api/apps/{app}/namespaces` with `format` set to `prompt` or `model-route`
- Change the variable declaration: `PUT /api/apps/{app}/namespaces/{ns}`, in the `schema` field
- Check while editing: `POST /api/schema/check` with the new format

## Upgrading and limits

- Older replicas do not know these formats and treat `prompt` as a single document. When rolling out across replicas, upgrade all of them before creating these namespaces.
- Apollo has no matching formats, so prompts imported from Apollo keep their original format. Create a `prompt` namespace afterwards and move them if you want the checks.
- Dbollo does not call models or fill in templates. Rollout by measured quality, evaluation gates and quotas are later 2.0 items, see the [roadmap](ROADMAP.en.md).
