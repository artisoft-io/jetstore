# JetRule Language Support

Syntax highlighting for the JetStore **JetRule** DSL (`.jr` files).

## Features

- Line comments (`#`)
- Strings with escape sequences
- Rule headers (`[RuleName, prop=val ...]:`) with rule-name and property highlighting
- Statement keywords: `class`, `lookup_table`, `triple`, `rule_sequence`, `main`, `jetstore_config`
- Declarators: `resource`, `volatile_resource`, `@JetCompilerDirective`
- Config/section properties: `$base_classes`, `$data_properties`, `$columns`, `$key`, `$main_rule_sets`, etc.
- Data types: `int`, `uint`, `long`, `ulong`, `double`, `text`, `date`, `datetime`, `bool`, `resource`, `array of`
- Constants: `true`, `false`, `null`
- Built-in functions: `create_uuid_resource`, `create_entity`
- Rule variables (`?var`)
- Namespaced identifiers (`rdf:type`, `am:AnalysisRoot`)
- Operators: `== != <= >= < > + - * / = -> and or not`

## Development

1. Open this folder in VS Code.
2. Press `F5` to launch the Extension Development Host.
3. Open any `.jr` file to see highlighting.

## Packaging

The packaged extension, `vscode-jetrule-<version>.vsix`, is committed beside the sources so it can
be installed without building it. **Rebuild it whenever the grammar, the snippets or the language
configuration change**, and bump `version` in `package.json` first, so an editor that has the
previous package installed takes the new one:

```bash
npx @vscode/vsce package --no-dependencies
code --install-extension vscode-jetrule-<version>.vsix
```

Delete the previous `.vsix` in the same commit; `.vscodeignore` keeps it out of the new package.
0.1.1 (2026-11-28) is the first rebuild: 0.1.0 still highlighted `$max_rule_exec`, `toText` and
`r?`, which the grammar had dropped. 0.1.2 (2026-12-24) adds `$client_supplied` and `$database`.

The grammar is derived from `jets/compilerv2/compiler/JetRule.g4`.
