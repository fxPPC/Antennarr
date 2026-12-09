# Autofeed module format (draft, schema 1)

Open Sources → Autofeed settings and choose **Upload Autofeed Module**.
Choose a provider-supplied JSON file. A new or replacement module is always
disabled. Once installed, its name, provider, version and enable/uninstall
controls appear. Enabling displays its service notices.

This initial schema is deliberately limited to local provider service
information. It does not make network requests, run code, collect account
credentials, or submit imports. Existing provider API integrations are not
supported yet. Future schemas can introduce narrowly scoped service metadata
operations separately.

Required properties:
- `schema_version`: integer 1.
- `name`, `provider`, `version`: non-empty strings, up to 120 bytes each.
- Optional `notices`: at most 100 objects, each containing a non-empty
  `title` (up to 200 bytes) and `message` (up to 2,000 bytes).

Unknown properties and unsupported schema versions are rejected. Files must
be no larger than 120 KiB in the UI. Notices are rendered as text, not HTML.
No signing, encryption, or new authentication system is required. Existing
admin access controls apply. Do not include secrets in module files.

An upgrade ignores the former built-in Autofeed configuration, including
previously enabled settings. The original settings file is left untouched
for archival purposes, but no longer read by this feature.

See [the synthetic example](autofeed.example.json).
