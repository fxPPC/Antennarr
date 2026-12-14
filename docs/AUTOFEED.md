# Autofeed JSON module specification

Autofeed uses schema 2 for JSON modules. Antennarr stores one module per installation and displays its notices in the admin interface when enabled. A fresh installation starts with no module. Schema 2 can also describe an account-list feed. Feed modules can be installed and inspected while authenticated provider connections and the scoped importer handoff are being developed.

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
| `refill_threshold` | Integer | Yes | Proposed queue low-water mark for the bound provider, from 1 to 1,000,000. |
| `pacing_seconds` | Integer | No | Proposed minimum interval between submission attempts, from 1 to 86,400 seconds. The proposed scheduler default is 63 seconds. |
| `max_age_days` | Integer | No | Proposed maximum age of an advertised revision, from 1 to 365 days. The proposed scheduler default is 10 days. |

A module with a feed installs disabled, and the API rejects attempts to enable it. Installation makes no network requests. Future feed execution requires operator approval of the HTTPS origin, an authenticated provider connection that can establish entitlement, and an importer that retains that provider scope. Feed URLs are module metadata visible to administrators. Keep access tokens out of them.

## Install and manage a module

Open **Sources → Autofeed settings** in the Antennarr admin interface.

| Operation | Result |
| --- | --- |
| **Upload Autofeed Module** | Installs the file and shows its name, provider, and version. The module starts disabled. |
| **Enable** | Shows the installed module's notices. |
| **Disable** | Hides the notices while keeping the installed module and its metadata. |
| **Replace Autofeed Module** | Replaces the current module and resets it to disabled. The `version` string is for display and does not control replacement. |
| **Uninstall** | Clears the installed module and its enabled state. |

Changes take effect immediately and persist across restarts. To update the text, upload a replacement and enable it again. Keep a copy of each JSON file you distribute so an administrator can reinstall an earlier revision.

## Administration API

Use the admin listener on port 39192 by default. Both requests require HTTP Basic authentication with the Antennarr admin credentials. Include `Content-Type: application/json` and the required `X-Antennarr-Request: 1` header on POST. See the [HTTP API reference](API.md) for listener and authentication details.

### Read the current state

`GET /api/autofeed` returns HTTP 200, `Content-Type: application/json`, and `Cache-Control: no-store`. With no installed module, the response is:

```json
{"module":null,"enabled":false}
```

After installation, `module` contains the module document and `enabled` describes notice visibility. The API returns module metadata and notices for both enabled and disabled modules. An empty `notices` property may be omitted from the response.

### Change the current state

`POST /api/autofeed` accepts one JSON object. The `action` is case-sensitive. Successful requests return HTTP 200 and the resulting state in the same format as GET.

| Operation | Request body |
| --- | --- |
| Install or replace | `{"action":"install","module":{"schema_version":2,"name":"Service notices","provider":"Example","version":"1.0"}}` |
| Enable | `{"action":"enable","enabled":true}` |
| Disable | `{"action":"enable","enabled":false}` |
| Uninstall | `{"action":"remove"}` |

Install requires a module object and rejects `enabled: true`. Enable and disable operate on the stored module and reject a supplied module object. Enabling requires an installed notice-only module. Omitting `enabled` on an `enable` request is equivalent to passing `false`. Remove rejects a supplied module object or `enabled: true`. Removing an already empty module slot succeeds.

| HTTP status | Meaning |
| --- | --- |
| 400 | Invalid JSON, oversized body, unknown property, unsupported schema or action, or invalid action parameters. |
| 401 | Missing or invalid admin credentials. |
| 403 | POST is missing the required mutation header or its value differs from `1`. |
| 500 | Antennarr could not read or save the module state. |
| 503 | Antennarr is restarting after an administration operation. |

Errors use plain-text response bodies. If a replacement fails validation, the previously installed module and its enabled state are preserved.

## Storage and upgrade behaviour

Antennarr saves the state in `config/autofeed-module.json` under its data directory. This file holds the module and enabled flag together. Uninstall writes the empty state. Full Antennarr backups include this file when present. Use the UI or API to manage it.

Existing schema 1 modules appear as uninstalled. Antennarr leaves the old module file in place until the next state change. To reuse the notices, save the source JSON with `schema_version` set to `2` and upload it. The former built-in Autofeed settings file is also ignored.

## Capabilities and security

Modules contain declarative data. The current implementation displays local notices and has no executable code, templates, HTML rendering, network access, credential collection, scheduled tasks, or access to the importer. There is no automatic polling, update, or expiry. To change notices, distribute a revised JSON file for an administrator to install.

The provider and version are author-supplied labels. Antennarr validates the document structure and applies its admin access controls. The format has no module signing or provider identity verification. Keep credentials, tokens, and private account details out of module files.
