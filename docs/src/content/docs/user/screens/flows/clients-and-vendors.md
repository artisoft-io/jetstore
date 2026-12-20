---
title: Clients & Vendors
description: The Clients & Vendors flow, which lists, adds and purges the clients of an installation and the vendors, or organisations, that send each client's files, and sets the global configuration of each.
kind: reference
---

The *Clients & Vendors* flow maintains the **clients**, whose data an installation holds, and for each
client its **vendors**, also called organisations, which send the client's files. Why the two are kept
apart is explained in [Clients, organisations and object types](/docs/user/concepts/clients-and-object-types/).

**Reach it** from the *JetStore Workspace* menu at the left of the top bar, *Clients & Vendors*.
Reading needs `jetstore_read`; adding, purging and saving a global configuration need
`client_config`, and a purge that deletes sessions needs `delete_session` as well.

## Step 1: select a client

![The client list: Any, CI (Clinical Intel) and JetsA, with the + Add and Purge Client buttons, and Close and Next below.](../../../../../assets/screenshots/user/screens/flows/clients-and-vendors/select-client.png)

| Column | What it shows |
|---|---|
| **Client Name** | The client's short name, such as `CI`. |
| **Client details** | A description. |
| **Last Updated At** | When the client was added or last changed. |

`Any` and `JetsA` are JetStore's own: they are the clients of its built-in pipeline entries,
`Jets_Loader` and `Embed_Input_Parts`.

| Button | What it does |
|---|---|
| **+ Add** | Opens the *Add Client* dialog. |
| **Purge Client** | Deletes the selected client from the database, its data with it, after listing what it deletes and asking you to confirm. See [Purging a client](#purging-a-client). |
| **Close** | Leaves the flow. |
| **Next** | Goes to the selected client's global configuration, then its vendors. A client must be selected. |

![The Add Client dialog: Client Name and Client Details, with Add and Cancel.](../../../../../assets/screenshots/user/screens/flows/clients-and-vendors/add-client-dialog.png)

| Field | Rule |
|---|---|
| **Client Name** | Required. A short name, up to 20 characters; it becomes part of the file keys and staging table names. Refused when it differs from an existing client's name only in letter case (`client_a` beside `Client_A`), naming that client, since a client's configuration script is found by its lower-cased name. |
| **Client Details** | Optional notes, up to 80 characters. |

**Add** creates the client, which then appears in the list.

### Purging a client

*Purge Client* removes a client from the installation: its data and its configuration. It replaced
*Delete Client* on 2026-12-04, which deleted the client's name from the list and left everything else
in the database, its vendors included.

It first lists what it will delete, and nothing is deleted before you confirm:

- **every session of the client**, each a file it loaded or a run of one of its pipelines, and every
  session that read one of them. They are deleted as *Delete* deletes them on the Home screen's
  [Session Registry](/docs/user/screens/home/) tab: they show as pending until the deletion has run;
- **the client's configuration**, deleted at once: the client and its vendors, its source
  configurations and their mappings, its process inputs, its pipeline entries, its rule
  configurations, and the file keys staged for it;
- **the client's staging tables**, the tables its files were loaded into, which are dropped.

It keeps the files on S3. It also does not change the workspace: the confirmation names the client's
initialisation script, `process_config/<client>_workspace_init_db.sql`. **Delete that file from the
workspace's repository**, if it is there, or the next reset of the clients' configuration loads the
client again.

*Purge Client* refuses, naming the reason, while any of these holds:

- a run of the client is pending or submitted; wait for it to end;
- a session of another client read one of the client's sessions;
- another client's pipeline entry reads one of the client's process inputs;
- another client's process input reads one of the client's staging tables.

If a file is loaded or a run starts between the list and your confirmation, it refuses as well; select
*Purge Client* again to review the new list.

Deleting sessions needs the `delete_session` capability as well as `client_config`. A client with no
session needs `client_config` alone, as *Delete Client* did; the same holds for *Purge Organization*.

## Step 2: the client's global configuration

The client's **global configuration**: a schema provider, as JSON, for every pipeline run of the
client's files. It sets what is true of all of them, such as their encoding or the layout of their
dates, below each vendor's, the pipeline configuration, the schema event and the source configuration.
What it may hold, and which level wins, are in
[Global configuration settings](/docs/user/concepts/global-configuration/).

![The client's global configuration step: the client CI, read-only, an empty Schema Provider JSON box, and Previous and Next.](../../../../../assets/screenshots/user/screens/flows/clients-and-vendors/client-global-config.png)

| Field | Rule |
|---|---|
| **Client Name** | The client, read-only. |
| **Schema Provider JSON** | Optional. A JSON object holding only the settings a global configuration may hold. Empty sets nothing. |

| Button | What it does |
|---|---|
| **Previous** | Back to the client list, without saving. |
| **Next** | Saves the configuration when you changed it, then goes to the client's vendors. Text that is not JSON stops here with a message; a key a global configuration does not hold is refused by the server, naming it. Saving needs `client_config`; going on without a change does not. |

## Step 3: the client's vendors

![The vendors of CI: one organisation, D1, the base vendor for Clinical Intel files, with the + Add, Show/Hide Select Row and Delete Organization buttons.](../../../../../assets/screenshots/user/screens/flows/clients-and-vendors/vendors.png)

| Column | What it shows |
|---|---|
| **Client Name** | The client. |
| **Client Organization** | The vendor's short name, such as `D1`. |
| **Organization details** | A description. |

| Button | What it does |
|---|---|
| **+ Add** | Opens the dialog that adds a vendor to the client. |
| **Show/Hide Select Row** | Shows or hides the column of tick boxes. |
| **Global Configuration** | Shown with the tick boxes, and enabled when a vendor is selected. Opens the vendor's global configuration. See [A vendor's global configuration](#a-vendors-global-configuration). |
| **Purge Organization** | Deletes the selected vendor from the database, its data with it, after listing what it deletes and asking you to confirm. See [Purging a vendor](#purging-a-vendor). |
| **Previous** | Back to the client list. |

![The dialog that adds a vendor: the client CI, read-only, the Vendor/Org Name and the Details.](../../../../../assets/screenshots/user/screens/flows/clients-and-vendors/add-vendor-dialog.png)

| Field | Rule |
|---|---|
| **Client Name** | The client, read-only. |
| **Vendor/Org Name** | Required. A short name, up to 20 characters. |
| **Details** | Optional notes, up to 80 characters. |

### A vendor's global configuration

*Global Configuration* opens a dialog with the selected vendor's **Schema Provider JSON**: the
settings for every pipeline run of the client's files from that vendor. They override the client's
and the workspace's, and each configuration of the run itself overrides them; see
[Global configuration settings](/docs/user/concepts/global-configuration/). **Save** stores it, and
an empty box sets nothing; **Cancel** closes the dialog. Saving needs `client_config`.

![The Organization Global Configuration dialog: an empty Schema Provider JSON box, with Save and Cancel.](../../../../../assets/screenshots/user/screens/flows/clients-and-vendors/vendor-global-config-dialog.png)

### Purging a vendor

*Purge Organization* does for one vendor what *Purge Client* does for a client. It replaced *Delete
Organization* on 2026-12-04, which deleted the vendor's name from the list and left its configuration
and data in the database.

It lists, and deletes once you confirm:

- **every session of the vendor**: each file loaded for it, each run of a pipeline reading one of its
  process inputs, and every session that read one of them, deleted as *Purge Client* deletes them;
- **the vendor's configuration**: the vendor, its source configurations and their mappings, the
  process inputs reading its files, every pipeline entry reading one of those process inputs
  (one of another vendor's that merges this vendor's input included), and the file keys staged for
  it;
- **the vendor's staging tables**, which are dropped.

It keeps the files on S3 and the client's rule configurations, which belong to the client's
processes rather than to a vendor. The confirmation names the client's initialisation script: **remove
the vendor's rows from it**, if it is there, or the next reset loads them again. It refuses for the
reasons *Purge Client* does, applied to the vendor. A vendor with an empty name is a vendor like any
other.
