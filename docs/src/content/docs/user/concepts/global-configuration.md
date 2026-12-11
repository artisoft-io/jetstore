---
title: Global configuration settings
description: The settings a pipeline run reads its input with, the levels they are set at from the workspace down to the run's own schema event, which level wins, and every place a schema provider can be written.
kind: explanation
sidebar:
  order: 10
---

A pipeline run reads its input with a set of settings: the file's encoding and delimiter, how it
quotes, the layout of its dates, and the run's **env**, the named values such as `$CLIENT` or
`$DATE_FILE_KEY` that a pipeline configuration refers to. JetStore assembles these settings, the run's
**schema provider**, when the run starts. Each piece comes from a level, and a higher level overrides a
lower one.

The **global configuration** is the three lowest levels: settings for every run of the workspace, of a
client, or of a client's vendor. Each is written as a schema provider, in JSON, as a source
configuration's is. Use it for what is true of every file at that level, for example a client whose
files are all `ISO-8859-1`, so that it is set once rather than in each source configuration.

## The levels, lowest first

| Level | Where it is written | What it may set |
|---|---|---|
| 1. The workspace | *Global Configuration*, in the *JetStore Workspace* menu | the settings below, and env |
| 2. The client | the *Global Configuration* step of the [Clients & Vendors](/docs/user/screens/flows/clients-and-vendors/) flow | the same |
| 3. The vendor (client organisation) | *Global Configuration* on the vendors table of the same flow | the same |
| 4. The pipeline configuration | the schema provider of the main input in the pipeline's `.pc.json` (`schema_providers`) | any schema provider setting |
| 5. The schema event | the event that registered the run's input: *Put Schema Event* on [Home](/docs/user/screens/home/), or a file in the schema triggers folder | any schema provider setting |
| 6. The process configuration | its `env_json` | env only |
| 7. The source configuration | the *Schema Provider JSON* page of the [Source Configuration](/docs/user/screens/flows/source-configuration/) flow; read for a run whose input is a file | the settings below, and env |

**A setting is taken from the highest level that sets it.** A setting left empty, `false` or `0` is not
set, and leaves the level below in force. Env entries are merged one by one: a client's
`{"env": {"$A": "1"}}` and a vendor's `{"env": {"$B": "2"}}` give a run of that vendor both.

**Levels 4 to 7 are the order a run has always applied**, the source configuration highest. The three
global levels are below all four, so adding a global configuration never changes a setting that the
pipeline, the event, the process or the source configuration already makes.

The run's own date and period variables (`$DATE_FILE_KEY`, `$YEAR`, `$MONTH`, `$DAY`,
`${MONTH_PERIOD}`, `${WEEK_PERIOD}`, `${DAY_PERIOD}`) are set by the run over levels 1 to 5, and
`$CLIENT` and `$OBJECT_TYPE` are the run's when no level sets them: set them in a global
configuration only if you mean every run below it to use your value.

After the seven levels, the pipeline configuration's `context` entries apply to the env: a `value`,
`file_key_component` or `partfile_key_component` entry replaces whatever the levels set, and a
`default_value` entry fills a variable only when no level set it.

The client and vendor whose levels apply are those of the run's main input: its `$CLIENT` and `$ORG`
when the pipeline configuration or the schema event sets them, otherwise the client and organisation
the input was registered under. The workspace is the installation's own.

## What a global configuration may hold

The same settings as a source configuration's schema provider:

`blank_field_markers`, `delimiter`, `detect_cr_as_eol`, `discard_file_headers`,
`drop_excedent_headers`, `encoding`, `enforce_row_max_length`, `enforce_row_min_length`, `env`,
`eol_byte`, `multi_columns_input`, `no_quotes`, `output_encoding`, `output_encoding_same_as_input`,
`quote_all_records`, `read_date_layout`, `reorder_columns_on_read`, `trim_columns`, `use_lazy_quotes`,
`use_lazy_quotes_special`, `variable_fields_per_record` and `write_date_layout`, and a `comment`.

For example:

```json
{
  "comment": "every file of this client",
  "encoding": "ISO-8859-1",
  "read_date_layout": "01/02/2006",
  "env": { "$REPORT_RECIPIENT": "ops@example.com" }
}
```

**Saving refuses anything else**, naming the key: a global configuration cannot set a file's format,
its columns or its input channel, which belong to a source or a pipeline. It also refuses text that is
not a JSON object, and a value of the wrong kind, such as a `delimiter` written as text: it is the
character's code, `59` for `;`. Leave the box empty to set nothing at that level.

## Setting it

Saving needs the `client_config` capability, and so do the workspace's dialog and the vendor's
button; the client's step shows its configuration to anyone who can open the flow.

- **The workspace's**: open the *JetStore Workspace* menu at the left of the top bar and choose
  *Global Configuration*. A dialog opens over the screen you are on, with the workspace's name and a
  *Schema Provider JSON* box; *Save* stores it. The workspace must be registered, which the
  installation does when it starts; if it is not, the dialog says so and cannot save.

  ![The Workspace Global Configuration dialog: the workspace jets_ws, an empty Schema Provider JSON box, and Save and Cancel.](../../../../assets/screenshots/user/concepts/global-configuration/workspace-global-config-dialog.png)

- **A client's**: in *Clients & Vendors*, select the client and press *Next*. The step shows the
  client's *Schema Provider JSON*; *Next* saves it when you changed it, and goes on to the vendors.
- **A vendor's**: on the vendors step, press *Show/Hide Select Row*, select the vendor and press
  *Global Configuration*. *Save* stores it.

## When it is read

**When a run starts.** The settings the start assembles are kept with the run, so every later step of
a run reads what its start read, and a change applies to runs started after it. A run that has started
is not affected.

**With no global configuration set, a run starts exactly as it did before the levels existed.**
