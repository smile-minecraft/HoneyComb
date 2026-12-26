# HoneyComb language plugins

Every display language in HoneyComb Studio is a declarative JSON language
plugin. No Go code is required to add a language or to override an existing
translation.

## Layout

Each built-in language lives in its own directory next to this README:

```
plugins/
  en/
    manifest.json
    messages.json
  zh-TW/
    manifest.json
    messages.json
  zh-CN/
    manifest.json
    messages.json
  ja/
    manifest.json
    messages.json
```

The directories are embedded into the desktop binary at build time. Built-in
languages are always listed in the order `en`, `zh-TW`, `zh-CN`, `ja`, followed
by external packs sorted by locale code.

## manifest.json

```json
{
  "id": "honeycomb.lang.zh-tw",
  "locale": "zh-TW",
  "nativeLabel": "繁體中文",
  "englishName": "Traditional Chinese",
  "aliases": ["zh-hant", "zh-hk", "zh-mo", "tw"],
  "fallback": "en",
  "version": "1.0.0",
  "maintainers": ["HoneyComb Team"],
  "messages": "messages.json"
}
```

| Field | Required | Notes |
|---|---|---|
| `id` | yes | Unique plugin id, for example `honeycomb.lang.ko`. |
| `locale` | yes | BCP-47 language code such as `ko`, `fr` or `zh-TW`. No whitespace. |
| `nativeLabel` | yes | Language name written in that language, for example `한국어`. |
| `englishName` | yes | Language name in English, for example `Korean`. |
| `aliases` | no | Extra codes that resolve to this language, for example `ko-kr`. No whitespace and no duplicates. |
| `fallback` | no | Language used for keys missing in this pack. Defaults to `en`. |
| `version` | no | Free-form version string for the pack. |
| `maintainers` | no | List of names credited for the pack. |
| `messages` | yes | Relative path to the translation file. Must stay inside the pack directory; absolute paths and `..` are rejected. |

## messages.json

`messages.json` is a flat JSON object mapping the English UI key to the
translated string:

```json
{
  "Settings": "설정",
  "Language packs": "언어 팩"
}
```

Keys are the English source strings. `en/messages.json` is the canonical base
key set; other languages should translate every key it lists. Any key missing
from a pack falls back through `fallback` and finally to English, so partial
packs are still safe to ship.

## Contributing a built-in language

1. Copy `plugins/en/` to `plugins/<locale>/`.
2. Edit `manifest.json` with the new `id`, `locale`, labels and aliases.
3. Translate `messages.json`, keeping every key from `plugins/en/messages.json`.
4. Run `go test ./apps/desktop/internal/i18n/...` to ensure the manifest is
   valid, placeholders match, and the zero-emoji rule holds.
5. Open a pull request. No Go files need to change.

If you are updating an existing built-in translation, only edit that language's
`messages.json` (and `manifest.json` when metadata changes).

## Format rules

- Plain text only. The desktop app enforces a zero system emoji invariant, so
  do not use emoji or emoji-style symbols in translations or metadata.
- Keep every `fmt` verb from the English key, in the same order and count:
  a key with `%d` must keep `%d`, a key with `%s` must keep `%s`, and `%%`
  must remain `%%`. You may reorder words around the verbs.
- Keep keys exactly as they appear in `en/messages.json`; do not translate the
  keys.
- UTF-8 encoding, no trailing comments.

## Local and external language packs

You can test a pack without rebuilding the app by dropping it into your
HoneyComb data directory (`~/.honeycomb/` on macOS and Linux):

- `~/.honeycomb/locales/<pack>/manifest.json` plus its messages file, using the
  standalone manifest format above. Use this for a new language such as `ko`
  or `fr`.
- `~/.honeycomb/plugins/<plugin>/manifest.json` for a HoneyComb plugin that
  contributes languages through `contributes.locales`:

```json
{
  "id": "com.example.locale-pack",
  "name": "Example Locale Pack",
  "version": "1.0.0",
  "runtime": "sobek",
  "entry": "main.js",
  "contributes": {
    "locales": [
      {
        "id": "com.example.locale-pack.fr",
        "locale": "fr",
        "nativeLabel": "Français",
        "englishName": "French",
        "aliases": ["fr-fr"],
        "fallback": "en",
        "path": "locales/fr.json"
      }
    ]
  }
}
```

An external pack with a `locale` that already exists merges into that language:
its strings win over the built-in ones while untouched keys keep the built-in
translations, and the language is relabelled as a plugin or custom pack in the
Language settings. An external pack with a new `locale` is registered as a new
selectable language.

Paths in manifests are resolved relative to the pack or plugin directory.
Absolute paths, `..` escapes and symlinks that leave the directory are rejected,
and a broken pack is skipped without affecting other languages. Use the Reload
language packs action in Language settings after changing files.
