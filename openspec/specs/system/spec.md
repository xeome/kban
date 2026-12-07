# system Specification

## Purpose

The whole-app rules for kban: which nodes they govern, how fresh what the browser shows must be, and what a failure leaves behind. Not required: load work on the registry, `~/.config/kban/boards`, because it holds about 20 lines.

## Requirements

### Requirement: Removal edits only the registry

The hub's removal request, `POST /api/remove`, and the browser's Remove button with its one confirm SHALL take boards off the registry and SHALL leave every board file as it is. A board whose file may still exist SHALL be removed only after one confirm that names it.

#### Scenario: Removing a live board after one confirm

- **WHEN** the user removes the live board `/p/TODO.json` from the hub and accepts the one confirm naming `p/TODO.json`
- **THEN** the registry does not list `/p/TODO.json`
- **AND** `/p/TODO.json` is unchanged

### Requirement: A removal keeps a registration made at the same moment

Where kban takes the registry lock, on Linux, macOS and the BSDs, a removal SHALL keep every registry line it was not asked to drop, including a line that `kban <file>` adds while the removal runs. On Windows, plan9, solaris, illumos and aix kban takes no registry lock, so there a registration made during a removal can be lost.

#### Scenario: Registering while another board is removed

- **WHEN** `kban /q/TODO.json` runs while `/p/TODO.json` is being removed
- **THEN** the registry lists `/q/TODO.json`

### Requirement: Gone boards grey within seconds

The hub SHALL list a board as gone once its file has not existed for about 5 seconds, and every tab SHALL show a gone board greyed with a Remove button.

#### Scenario: Deleting a board's folder

- **WHEN** `/p` is deleted
- **THEN** within about 5 seconds every tab shows `TODO.json` greyed
- **AND** it turns normal when `/p/TODO.json` returns

### Requirement: An unreadable folder is not gone

The hub SHALL NOT list a board as gone while its folder exists but cannot be read, because its file may still be there.

#### Scenario: Making a board's folder unreadable

- **WHEN** `/p` is made unreadable with `chmod 000 /p`
- **THEN** after 10 seconds no tab shows `TODO.json` greyed

### Requirement: A failed removal changes nothing

A removal the hub cannot write SHALL leave the registry as it was, and the browser SHALL show the error and keep the board's row.

#### Scenario: Removing with a read-only registry folder

- **WHEN** the folder holding `~/.config/kban/boards` is read-only and the user removes `/p/TODO.json`
- **THEN** the registry keeps its lines
- **AND** the browser shows the error and keeps the row

### Requirement: The browser lays out a session page

The browser SHALL lay out a session page from the session stream it already receives; the hub serves no layout state.

#### Scenario: Receiving the first report on a desktop

- **WHEN** a session's first report arrives on its open page
- **THEN** the page shows a Questions tab and a Reports tab without a reload, one pane at a time at full width

### Requirement: The browser opens a full-screen diagram viewer

The browser SHALL open a rendered Mermaid diagram in a full-screen viewer where the user can zoom and pan.

#### Scenario: Viewing a report flowchart

- **WHEN** the user clicks the rendered flowchart `A --> B` in a report
- **THEN** the viewer opens at the smaller of screen fit and twice the diagram's natural size and lets the user zoom and pan without changing the report
