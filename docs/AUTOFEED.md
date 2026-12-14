# Autofeed JSON module specification

Autofeed uses schema 2 for JSON modules. Antennarr stores one module per installation and displays its notices in the admin interface when enabled. A fresh installation starts with no module. Schema 2 can also discover and import revisions from an account-list index served by a provider to its authenticated subscribers.

## Author a module

Save a UTF-8 JSON file with one object at the root. Use the [example module](autofeed.example.json) as a starting point.

| Property | Type | Required | Accepted values |
| --- | --- | --- | --- |
| `schema_version` | Integer | Yes | `2`. Identifies the document format. |
| `name` | String | Yes | Display name, up to 120 bytes. |
| `provider` | String | Yes | Provider display label, up to 120 bytes. |
| `version` | String | Yes | Author-assigned module version, up to 120 bytes. Semantic versioning is optional. |
| `feed` | Object | No | Account-list index configuration. Omit it for a notice-only module. |
| `notices` | Array | No | Up to 100 notice objects. Omit this property or use `[]` for a module without notices. An explicit `null` is also accepted as empty. |

Each notice has these properties.

| Property | Type | Required | Accepted values |
| --- | --- | --- | --- |
| `title` | String | Yes | Notice heading, up to 200 bytes. |
| `message` | String | Yes | Notice body, up to 2,000 bytes. |

Every required string must contain a non-whitespace character. Limits apply to decoded UTF-8 bytes, so a character can count as more than one byte. Leading and trailing whitespace count towards the limit. Use the exact property names shown here and include each property only once. The API rejects duplicate or unknown properties, invalid UTF-8, unsupported schema versions, and trailing data after the JSON object.

The web interface accepts files up to **120 KiB (122,880 bytes)**. The API accepts request bodies up to **128 KiB (131,072 bytes)**, including the surrounding action object. Both the per-field limits and the applicable size limit apply. Notices display in array order as plain text.

```json
{
  "schema_version": 2,
  "name": "Example service notices",
  "provider": "Example provider",
  "version": "1.0.0",
  "notices": [
    {
      "title": "Scheduled maintenance",
      "message": "Service may be intermittently unavailable during the weekend."
    }
  ]
}
```

## Describe a provider feed

| Property | Type | Required | Accepted values |
| --- | --- | --- | --- |
| `url` | String | Yes | Absolute public HTTPS index URL, up to 2,048 bytes. URL user information and fragments are rejected. |
| `format` | String | Yes | `antennarr-account-list-index-v1`. |
| `refill_threshold` | Integer | Yes | Queue low-water mark for the bound provider, from 1 to 1,000,000. |
| `pacing_seconds` | Integer | No | Minimum interval between submission attempts, from 1 to 86,400 seconds. The default is 63 seconds. |
| `max_age_days` | Integer | No | Maximum age of an advertised revision, from 1 to 365 days. The default is 10 days. |

A feed installs disabled and makes no requests until an administrator approves a provider connection and enables it. The provider must serve an entitlement-scoped index at the configured URL and require the subscriber's bearer token for both the index and its lists. The index response is the provider's assertion that the authenticated subscriber may import those lists. Use a token scoped to reading the subscriber's inventory. Keep tokens out of all module and index fields.

### Provider index

Serve a UTF-8 JSON object with one `lists` array. A decoded response may contain at most 1 MiB and 1,000 descriptors. An empty array signals that no revisions are advertised.

```json
{
  "lists": [
    {
      "id": "primary",
      "revision": 12,
      "url": "https://inventory.example.com/lists/primary/12",
      "published_at": "2026-12-14T20:00:00Z"
    }
  ]
}
```

| Property | Requirement |
| --- | --- |
| `id` | A stable ID of 1–128 ASCII letters, digits, dots, underscores, or hyphens. Each ID appears once per response. |
| `revision` | Integer from 1 to 2,147,483,647. Increment it whenever the listed URL, publication time, or contents change. A new revision may reuse the URL. |
| `url` | Absolute HTTPS URL on the approved index origin, up to 2,048 UTF-8 bytes after decoding. URL user information and fragments are rejected. |
| `url_encoding` | Optional. `plain` is the default. `base64` uses standard Base64 and includes padding where required. Antennarr decodes it once. |
| `published_at` | RFC 3339 timestamp with an explicit timezone. A timestamp more than five minutes in the future is rejected. |

Antennarr rejects duplicate and unknown fields, invalid UTF-8, and trailing data. The index and list download paths reject redirects and apply public-address and DNS checks. The bearer token is sent only on the exact index and selected list requests to the approved HTTPS origin. Linked lists inside an account list are outside the authorised snapshot. The importer handles formats, deduplication, provider account credentials, and roster assignment for the submitted list.

### Scheduler and receipts

The scheduler checks the queue for accounts imported through this connection and starts at most one provider import at a time. It waits while the count is at or above the threshold, or when the count is unavailable. A completed import can take the queue above the threshold. Antennarr gates the next attempt and does not split the current list.

The index request has a 30-second deadline. If the provider returns an ETag, an HTTP 304 reuses the last saved snapshot. Among eligible revisions, Antennarr chooses the newest publication timestamp, then the lexicographically first ID on ties. It skips stale and previously completed revisions and detects changed descriptors that reuse a revision number. Up to 10,000 distinct list IDs are tracked for each binding. When the provider withdraws a list from the index, it stops being eligible. Previously imported accounts remain in the catalogue.

Import attempts are spaced by `pacing_seconds`. Temporary failures use backoff and respect a longer `Retry-After` from the index or list. HTTP 401 and 403 pause the feed until the operator updates the connection or selects **Retry provider feed**. Job receipts are reconciled after restart, and catalogued accounts are deduplicated on retry. A successful import containing only existing accounts completes the revision.

## Install and manage a module

Open **Sources → Autofeed settings** in the Antennarr admin interface.

| Operation | Result |
| --- | --- |
| **Upload Autofeed Module** | Installs the file and shows its name, provider, and version. The module starts disabled. |
| **Approve provider connection** | Enter a connection name and the provider-issued bearer token. Check the displayed HTTPS origin before approving. |
| **Enable** | Shows notices and starts discovery for a feed with an approved connection. |
| **Disable** | Hides notices and cancels unfinished feed work. Previously committed accounts stay in the catalogue. |
| **Replace Autofeed Module** | Replaces the current module and resets it to disabled. The `version` string is for display and does not control replacement. |
| **Uninstall** | Clears the installed module and its enabled state. |

Changes take effect immediately and persist across restarts. A replacement requires renewed approval. Receipts carry forward only when the index URL and format match and the operator rebinds the same named connection to the same origin. Removing the connection or uninstalling clears feed state and preserves committed accounts. To update the text, upload a replacement and enable it again. Keep a copy of each JSON file you distribute so an administrator can reinstall an earlier revision.

## Administration API

Use the admin listener on port 39192 by default. Both requests require HTTP Basic authentication with the Antennarr admin credentials. Include `Content-Type: application/json` and the required `X-Antennarr-Request: 1` header on POST. See the [HTTP API reference](API.md) for listener and authentication details.

### Read the current state

`GET /api/autofeed` returns HTTP 200, `Content-Type: application/json`, and `Cache-Control: no-store`. With no installed module, the response is:

```json
{"module":null,"enabled":false}
```

After installation, `module` contains the module document and `enabled` describes activation. Feed status includes the connection, approved origin, queue count, pause reason, latest refresh and attempt times, latest list revision, and import job counts when available. Tokens and discovered list URLs are omitted. The API returns module metadata and notices for both enabled and disabled modules. An empty `notices` property may be omitted from the response.

### Change the current state

`POST /api/autofeed` accepts one JSON object. The `action` is case-sensitive. Successful requests return HTTP 200 and the resulting state in the same format as GET.

| Operation | Request body |
| --- | --- |
| Install or replace | `{"action":"install","module":{"schema_version":2,"name":"Service notices","provider":"Example","version":"1.0"}}` |
| Enable | `{"action":"enable","enabled":true}` |
| Disable | `{"action":"enable","enabled":false}` |
| Bind a provider connection | `{"action":"bind","connection":{"name":"Example inventory","origin":"https://inventory.example.com","token":"example-token"}}` |
| Remove connection | `{"action":"unbind"}` |
| Retry after an authentication pause | `{"action":"retry"}` |
| Uninstall | `{"action":"remove"}` |

Install requires a module object and rejects `enabled: true`. Enable and disable operate on the stored module and reject a supplied module object. Enabling requires an installed module and, for feeds, an approved connection. Binding disables the feed until it is explicitly enabled. To reapprove the same connection and retain its token, use the same name and origin and omit the token. Omitting `enabled` on an `enable` request is equivalent to passing `false`. Remove rejects a supplied module object or `enabled: true`. Removing an already empty module slot succeeds.

| HTTP status | Meaning |
| --- | --- |
| 400 | Invalid JSON, oversized body, unknown property, unsupported schema or action, or invalid action parameters. |
| 401 | Missing or invalid admin credentials. |
| 403 | POST is missing the required mutation header or its value differs from `1`. |
| 500 | Antennarr could not read or save the module state. |
| 503 | Antennarr is restarting after an administration operation. |

Errors use plain-text response bodies. If a replacement fails validation, the previously installed module and its enabled state are preserved.

## Storage and upgrade behaviour

Antennarr saves the state in `config/autofeed-module.json` under its data directory. This admin-private file holds the module, enabled flag, connection credentials, and scheduler state. The token is stored with restricted file permissions. Treat full backups as sensitive because they include this file. Uninstall writes the empty state. Full Antennarr backups include this file when present. Use the UI or API to manage it.

Existing schema 1 modules appear as uninstalled. Antennarr leaves the old module file in place until the next state change. To reuse the notices, save the source JSON with `schema_version` set to `2` and upload it. The former built-in Autofeed settings file is also ignored.

## Capabilities and security

Modules contain declarative data. Antennarr owns all network requests and scheduling. No module can execute code, render HTML, read credentials, or directly call the importer. To change notices or feed settings, distribute a revised JSON file for the administrator to install.

The provider and version are author-supplied labels. Antennarr validates the document structure and applies its admin access controls. The format has no module signing or provider identity verification. Keep credentials, tokens, and private account details out of module files.
