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
| 4. The pipeline configuration | the schema provider of the main input in the process's `.pc.json` (`schema_providers`) | any schema provider setting |
| 5. The schema event | the event that registered the run's input: *Put Schema Event* on [Home](/docs/user/screens/home/), or a file in the schema triggers folder | any schema provider setting |
| 6. The process configuration | its `env_json`, in the process's row (see [the process configuration](/docs/developer/workspace/system-tables/#table-process_config)) | env only |
| 7. The source configuration | the *Schema Provider JSON* page of the [Source Configuration](/docs/user/screens/flows/source-configuration/) flow; read for a run whose input is a file | the settings below, and env |

Level 4 is the process's **pipeline configuration**, the `.pc.json` file, and not the client's
*pipeline entry*, made in the *Pipeline Configuration* flow, which sets no schema provider; see
[a word on names](/docs/user/concepts/pipelines-and-sessions/#process-pipeline-entry-run).
From 2026-12-11 until 2026-12-13 this page called level 4 the pipeline definition.

**A setting is taken from the highest level that sets it.** A setting left empty, `false` or `0` is not
set, and leaves the level below in force. Env entries are merged one by one: a client's
`{"env": {"$A": "1"}}` and a vendor's `{"env": {"$B": "2"}}` give a run of that vendor both.

**Levels 4 to 7 are the order a run has always applied**, the source configuration highest. The three
global levels are below all four, so adding a global configuration never changes a setting that the
pipeline configuration, the event, the process or the source configuration already makes.

**The run sets some env variables itself.** Its start sets the run's date and period variables
(`$DATE_FILE_KEY`, `$YEAR`, `$MONTH`, `$DAY`, `${MONTH_PERIOD}`, `${WEEK_PERIOD}`, `${DAY_PERIOD}`)
over levels 1 to 5, so only the process or the source configuration can replace them. It fills
`$CLIENT` and `$OBJECT_TYPE` from the run's registration when no level sets them. A global
configuration may set none of these, nor the run's other variables:
[saving refuses them](#variables-the-run-sets-itself).

After the seven levels, the pipeline configuration's `context` entries apply to the env: a `value`,
`file_key_component` or `partfile_key_component` entry replaces whatever the levels set, and a
`default_value` entry fills a variable only when no level set it.

The client and vendor whose levels apply are those of the run's main input: its `$CLIENT` and `$ORG`
when the pipeline configuration or the schema event sets them, otherwise the client and organisation
the input was registered under. The workspace is the installation's own. The two are not read
alike. An empty `$ORG` is an organisation, since some clients' organisations are the empty string,
so it is taken as given and the client's level for organisation `""` is read. A client cannot be
empty, so an empty `$CLIENT` names none and the registered client is used. **A run that still has no
client is refused at its start** (since 2026-12-13), with an error naming its workspace and the two
places the client was looked for, which reaches the run's failure notification like any other start
error. Until then the start logged a warning and went on, because nothing that registered a run's
input refused an empty client; since the same date the database does (see
[the system tables](/docs/developer/workspace/system-tables/#a-client-is-never-empty)).

**Which levels are read is decided before any of them is merged.** The start takes `$CLIENT` and
`$ORG` as levels 4 and 5 leave them, reads the client's and the vendor's levels, and only then merges
levels 1 to 3. So a `$CLIENT` or `$ORG` written at a global level never changes which client's or
vendor's levels a run reads, and since 2026-12-11 saving refuses both. Levels 6 and 7 are merged after
the global levels, so a `$CLIENT` or `$ORG` set in the process configuration's `env_json`, or the
source configuration's client and organisation that a file input's run puts in its env, change the
run's env from that point and not which global levels it read. The code is `applyGlobalConfig`, called
from the sharding start `shardingInitializeCpipes`, in `jets/compute_pipes/`.

## What a global configuration may hold

The same settings as a source configuration's schema provider:

`blank_field_markers`, `delimiter`, `detect_cr_as_eol`, `discard_file_headers`,
`drop_excedent_headers`, `encoding`, `enforce_row_max_length`, `enforce_row_min_length`, `env`,
`eol_byte`, `multi_columns_input`, `no_quotes`, `output_encoding`, `output_encoding_same_as_input`,
`quote_all_records`, `read_date_layout`, `reorder_columns_on_read`, `trim_columns`, `use_lazy_quotes`,
`use_lazy_quotes_special`, `variable_fields_per_record` and `write_date_layout`, and a `comment`.

`reorder_columns_on_read` gives each of the main input's file columns its position in the file, and
may come with `drop_excedent_headers` when the file has more columns than the layout. Since 2026-12-11
the csv and xlsx readers take the file's fields in that order before they cut and cast them, and refuse
a reorder that does not give one position to each file column; the parquet and fixed-width readers do
not apply it. See
[Reading a file whose columns are in another order](/docs/developer/compute-pipes/notes/reorder-columns-on-read/).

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

### Variables the run sets itself

**Saving also refuses an `env` entry for a variable the run's start sets**, naming each one and why.
At a global level such a value would either change nothing or replace the run's own value in every run
below it:

| Variables | The run's start sets them | So a global value |
|---|---|---|
| `$DATE_FILE_KEY`, `$YEAR`, `$MONTH`, `$DAY`, `${MONTH_PERIOD}`, `${WEEK_PERIOD}`, `${DAY_PERIOD}`, `$INFER_BACKEND`, `${TABLE_NAME}`, `${SOURCE_TYPE}`, `$FILE_KEY`, `$SESSIONID`, `$PROCESS_NAME`, `$PATH_FILE_KEY`, `$NAME_FILE_KEY`, `$FULL_INPUT_FILE_KEY`, `$INPUT_BUCKET`, `$MAIN_SCHEMA_NAME`, `$SHARD_ID`, `$JETS_PARTITION_LABEL`, and the sizes of the input: `$MULTI_STEP_SHARDING`, `multi_step_sharding`, `${TOTAL_FILE_SIZE}`, `total_file_size_bytes`, `${TOTAL_FILE_SIZE_GB}`, `total_file_size_gb`, `$NBR_PARTITIONS`, `nbr_partitions`, `$MAIN_INPUT_ROW_COUNT`, `main_input_row_count` | on every run, after the global levels are merged | does nothing |
| `$CLIENT`, `$OBJECT_TYPE` | from the run's registration, only when no level sets them | would replace every run's own |
| `$ORG` (for a file input), `${REQUEST_ID}` (for a run that has one), `$DOMAIN_TABLE_SESSIONID` (for a domain table input) | for some runs only | would apply to every other run |

Other env entries are the configuration's own, including names that only resemble these, such as
`$CLIENT_NAME`.

**A global configuration saved before saving refused these is not changed.** A run reads it as it did:
a variable of the first row is still replaced by the run's, and one of the other two rows still
applies. Its next save is refused until the entry is removed.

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
