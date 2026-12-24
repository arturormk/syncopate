# Syncopate — Blueprint

## 1. Overview

**Syncopate — File transfers at your own tempo.**

Syncopate is a terminal user interface (TUI) for copying and updating a directory tree using `rsync`.

Its purpose is deliberately narrow:

> Copy the contents of a source directory to a destination directory, preserving file attributes, skipping files that are already up to date, allowing interruption and resumption, and clearly showing what is happening and how much work remains.

Syncopate is not a backup management system. It does not manage snapshots, schedules, retention policies, or historical file versions.

It is a convenient and informative frontend to `rsync`, not a replacement for it.

## 2. Usage

The primary interface should be:

```bash
syncopate SOURCE DESTINATION
```

For example:

```bash
syncopate ~/work /mnt/projects/work
```

This copies the **contents** of `~/work` into `/mnt/projects/work`.

Running the same command again updates the destination incrementally, copying only new or changed files.

Running it after an interrupted transfer continues the operation without unnecessarily copying files already completed.

Initially, only local directory-to-directory transfers are required.

Remote transfers over SSH may be considered later, but should not influence the initial architecture unnecessarily.

### Command-line options

Keep the command-line interface minimal.

Useful initial options:

- `--dry-run`: Preview what would change without copying anything.
- `--checksum`: Compare file contents using checksums rather than the normal rsync quick check.
- `--delete`: Also delete destination entries that the source no longer has, after showing them and asking (see section 3).
- `--yes`: Accept deletions and warnings without asking, for scripts. It never overrides a refusal (see section 7).
- `--help`: Display usage.

Additional options should only be introduced when justified by real use cases.

## 3. Transfer semantics

Use the installed `rsync` executable as the transfer engine.

Do not implement an independent file transfer mechanism.

### Preservation of attributes

Transfers should preserve, where supported and permitted:

- File and directory permissions.
- Ownership and group membership.
- Modification timestamps.
- Symbolic links.
- Hard links.
- Access control lists (ACLs).
- Extended attributes.
- Sparse-file storage where appropriate.

The intended baseline corresponds approximately to:

```bash
rsync -aHAX --numeric-ids \
    --info=progress2 \
    SOURCE/ DESTINATION/
```

The implementation should account for the differences between running as an ordinary user and running as root. It must not silently claim to preserve ownership or attributes that it cannot preserve.

Sparse-file handling may be enabled where appropriate, subject to compatibility with the chosen partial-transfer mechanism.

### Update behaviour

- New files are copied.
- Changed files are updated.
- Unchanged files are skipped.
- Existing destination files not present in the source are retained.
- Source files are never modified.
- File metadata is preserved as far as permissions and filesystem capabilities permit.

**Deletion is not part of Syncopate's default behaviour.**

Do not use `rsync --delete` by default.

This is particularly important because the destination is typically a backup or archival copy.

### Synchronizing deletions

With `--delete`, the destination is made to match what the source currently holds. Because a mistake here destroys the backup:

- Show the number, total size and names of the entries to delete, and require approval before anything is written.
- When there is more to delete than there are files both sides share, the destination is probably the wrong one: require typing `delete` instead of a single key.
- Cap rsync with `--max-delete` at the number approved. If the destination has gained entries since, rsync stops deleting and the run is reported as incomplete.
- Do not pass `--delete` to rsync at all when the plan has nothing to delete.
- Delete nothing if the source could not be read completely.
- Refuse if the source is empty, or if another filesystem is mounted inside the destination.
- Delete before copying, so that the space is available to the new files.

Without a terminal to ask on, a plan that needs approval is declined unless `--yes` was given.

### Directory semantics

The destination should contain the contents of the source directory, not an additional directory named after the source.

The application should consistently implement the equivalent of rsync's trailing-slash source semantics, regardless of whether the user supplies a trailing slash.

## 4. Terminal user interface

The TUI is the main reason Syncopate exists.

It should be clean, compact, responsive, and informative, rather than a decorated terminal log.

Go with Bubble Tea is a reasonable implementation choice, but Claude may select another suitable language or framework if there is a compelling reason.

### Suggested interface

```text
Syncopate
──────────────────────────────────────────────────────────

Source       /home/arturo/work
Destination  /mnt/projects/work

Status       Transferring

Progress     ███████████████████░░░░░░░░░░  63.4%

Transferred  571.2 GB / 900.8 GB
Remaining    329.6 GB
Files        128,450 / 193,820
Speed        154.3 MB/s
ETA          35m 36s

Current      projects/archive/assets/large-file.dat

──────────────────────────────────────────────────────────
Space   Pause          Ctrl+C  Interrupt safely
```

This is an illustration, not a rigid layout specification.

The UI should adapt gracefully to different terminal dimensions.

### Required information

Show, where reliably available:

1. Current phase or status.
2. Source and destination paths.
3. Overall transfer progress.
4. Amount of data transferred.
5. Amount of data remaining.
6. Number of files processed and remaining.
7. Current transfer speed.
8. Estimated completion time.
9. Currently transferring file.
10. Errors and warnings.

Do not confuse total source size with the amount of data requiring transfer.

For example, if the source contains 900 GB but only 20 GB needs updating, the progress display should explain that 20 GB is the current transfer workload.

### Music

The `m` key turns on a rhythm whose tempo follows the transfer speed, for whoever is waiting for a long copy:

- Off by default, and silent whenever no data is arriving.
- The `r` key goes through a few rhythms, like those of a toy keyboard. Each is a small table of steps, so adding one is cheap.
- The tempo agrees with the tempo name shown next to the speed.
- No audio library, sound files or package dependencies: the program synthesizes the sound and pipes it to a player already in the system. Without one, say so and carry on.
- Sound must never delay or affect the transfer.

### Transfer phases

Explicitly distinguish phases such as:

- **Scanning:** Discovering files and determining the transfer workload.
- **Review:** Waiting for approval, when there are deletions or warnings to accept.
- **Deleting:** Removing what the source no longer has, with `--delete`.
- **Transferring:** Copying or updating data.
- **Finishing:** Final metadata updates and other remaining rsync operations.
- **Completed:** Transfer finished successfully.
- **Interrupted:** Transfer stopped safely and can be restarted.
- **Failed:** An error prevented successful completion.

The scanning phase is important. A long pause before the first progress bar appears should not look like a frozen application.

## 5. Progress reporting

This is the principal engineering challenge.

Rsync already performs the transfer correctly. Syncopate must make its progress understandable.

Investigate the suitability of:

- `--info=progress2`
- `--out-format`
- `--stats`
- `--no-inc-recursive`
- Other documented rsync output facilities.

Using `--no-inc-recursive` may provide a stable file list before transfer begins, at the cost of additional scanning time and memory consumption.

Claude should evaluate this tradeoff rather than assuming rsync's normal output provides an accurate overall percentage.

A separate dry-run inventory pass may be appropriate, but should not be introduced merely to make the interface appear more precise.

### Accuracy requirements

**Never fabricate progress, throughput, or completion estimates.**

When the total workload is unknown, show that it is being determined.

When an estimate changes, update the display.

When an ETA is unreliable, indicate that it is unavailable or approximate.

A useful estimate is preferable to artificial precision.

File counts and byte counts must be labelled clearly so users can distinguish files examined, files requiring transfer, and files completed.

### Output parsing

Avoid depending on fragile assumptions about rsync's terminal output.

If parsing human-readable progress is unavoidable:

- Use a controlled locale such as `LC_ALL=C`.
- Handle carriage returns and terminal control characters.
- Test against representative output from supported rsync versions.
- Separate parsing logic from TUI rendering.
- Treat malformed or unexpected output gracefully.

Syncopate must use rsync's actual exit status to determine success or failure.

## 6. Interruption and resumption

A principal requirement is that the user can interrupt a transfer at any point and resume it later.

### Interruption

When the user presses Ctrl+C:

1. Stop the transfer gracefully.
2. Ensure the rsync subprocess is terminated and reaped.
3. Preserve already completed files.
4. Retain useful partial-transfer data where supported.
5. Restore the terminal to its normal state.
6. Report that the operation was interrupted.

The application must also handle termination signals and unexpected subprocess failures appropriately.

Investigate rsync's `--partial` and `--partial-dir` facilities.

Avoid `--inplace` by default, especially because the destination may be a Btrfs filesystem using copy-on-write and compression.

### Pausing

The space bar pauses the transfer and continues it, without ending the run:

- Suspend and resume the whole rsync process group (`SIGSTOP` and `SIGCONT`).
- Show clearly that the transfer is paused, and leave the paused time out of the average speed and the ETA.
- Ctrl+C must still work while paused, and keep the partial file as usual.

A pause lasts only as long as Syncopate runs. To continue after closing it or restarting the computer, interrupt and repeat the command.

### Resumption

Resumption should require nothing more than repeating the original command:

```bash
syncopate ~/work /mnt/projects/work
```

Rsync should determine which files are already up to date and what remains to be transferred.

Partially transferred large files should be handled intelligently using rsync's documented mechanisms.

A persistent database or job registry should not be required for the initial version.

**Resumability must rely primarily on rsync, not on Syncopate maintaining an independent record of completed files.**

## 7. Filesystem and safety considerations

The initial use case involves copying approximately 900 GB from an SSD to a Seagate BarraCuda 8 TB SMR hard disk formatted with Btrfs and Zstandard compression.

Syncopate must not assume that either filesystem is Btrfs.

It should operate normally with common Linux filesystems such as ext4, XFS, and Btrfs.

### Safety requirements

- Never delete source files.
- Never delete destination files by default, and with `--delete` never more than the user approved.
- Distinguish refusals from warnings: `--yes` accepts warnings and deletions, but nothing overrides a refusal.
- Never invoke a shell to interpolate user-supplied paths; launch rsync using an argument array.
- Handle spaces, Unicode and unusual filename characters correctly.
- Reject identical source and destination directories.
- Reject a destination nested inside the source, to avoid recursive copying.
- Detect inaccessible directories and unsupported operations.
- Detect and report insufficient destination space where feasible.
- Report permission errors without hiding them.
- Preserve rsync error messages for diagnostics.
- Do not report success until rsync has successfully exited.

The application should validate source and destination paths before beginning, and avoid silently writing into an unintended directory when a backup disk is not mounted.

If the destination is missing, the initial implementation may require that it already exist rather than creating it automatically.

A particularly important case is `/mnt/projects/work`: if `/mnt/projects` is not mounted, Syncopate must not silently write hundreds of gigabytes into the underlying SSD directory.

## 8. Error handling

The user should never have to decipher an unformatted stream of rsync diagnostics merely to understand whether the transfer succeeded.

Display clear statuses such as:

- Completed successfully.
- Completed with some files skipped or errors reported.
- Interrupted by user.
- Destination filesystem full.
- Permission denied.
- Source or destination unavailable.
- Rsync terminated unexpectedly.

Retain diagnostic details, including rsync's exit code and relevant stderr output.

A partial transfer must not be presented as a successful complete backup.

## 9. Architecture

Prefer a small, straightforward architecture.

Suggested separation:

**Transfer engine**
- Starts and manages the rsync subprocess.
- Handles arguments, signals, interruption, and exit status.

**Progress parser**
- Interprets output from rsync.
- Produces structured progress events.
- Does not depend on terminal rendering.

**TUI**
- Displays status, progress, speed, ETA and errors.
- Handles user input.
- Does not implement transfer logic.

**CLI**
- Parses arguments.
- Validates paths and options.
- Starts the application.

Avoid introducing databases, network services, plugin systems, or elaborate abstractions without a demonstrated requirement.

The application should remain easy to build, install, understand and maintain.

## 10. Testing

The implementation should include automated tests, particularly for progress parsing and interruption handling.

At minimum, test:

1. Initial copy to an empty destination.
2. Repeating the operation with no changes.
3. Updating a modified file.
4. Adding new files.
5. Removing a source file and confirming the destination copy is retained.
6. Interrupting a large transfer and restarting it.
7. Filenames containing spaces, Unicode and unusual characters.
8. Symbolic links and hard links.
9. File permissions, ownership, ACLs and extended attributes.
10. Empty directories and zero-length files.
11. Permission errors.
12. Insufficient destination space.
13. Missing or unmounted destination.
14. Malformed or unexpected rsync progress output.
15. Running with an ordinary user account and with elevated privileges.
16. With `--delete`: approving, declining, previewing, an empty source, a source with errors, and a destination that changes after approval.
17. Pausing, continuing, and interrupting while paused.

Tests should use temporary directories and generated data. They must never depend on or modify real backup directories.

Where practical, compare Syncopate's results against equivalent direct rsync operations.

## 11. Non-goals

The following are explicitly out of scope for the initial project:

- Backup scheduling.
- Snapshot creation or management.
- Backup retention policies.
- Historical version browsing.
- File restoration interfaces.
- Deduplication engines.
- Cloud storage integrations.
- Custom transfer protocols.
- Replacing rsync.
- Distributed transfers.
- Background daemon operation.
- Graphical desktop interfaces.
- A complete frontend for every rsync option.

Some of these may eventually belong to a separate project called **Synctuary**, but they should not complicate Syncopate.

## 12. Development priorities

Implement in this order:

**Milestone 1 — Working transfer**

A functioning local-directory transfer backed by rsync, with correct attribute preservation, safe path handling, and basic TUI output.

**Milestone 2 — Meaningful progress**

Scanning status, overall progress, transferred and remaining data, speed, and ETA where supported.

**Milestone 3 — Reliable interruption**

Graceful Ctrl+C handling, partial-transfer preservation, restart and update behaviour.

**Milestone 4 — Robustness**

Comprehensive error reporting, automated tests, handling edge cases, and terminal resizing.

**Milestone 5 — Release**

README, usage documentation, installation instructions, licence, and distributable executable.

Do not proceed to unrelated features until the core workflow is reliable.

## 13. Definition of done

Syncopate 1.0 is ready when a user can execute:

```bash
syncopate ~/work /mnt/projects/work
```

And confidently:

- Copy a large directory tree.
- See what the application is doing.
- Understand how much data remains to transfer.
- Interrupt the transfer without losing completed work.
- Repeat the command to continue.
- Repeat the command again days later to update the copy.
- Remove from the copy what the source no longer has, when asked to, without surprises.
- Preserve expected file attributes.
- Trust the reported completion or failure status.

The resulting destination should be equivalent to what a correctly configured rsync invocation would have produced.

**The guiding principle:**

> Let rsync do the copying. Make Syncopate responsible for making that copying pleasant, understandable, and controllable.


