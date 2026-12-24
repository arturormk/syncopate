# Syncopate

*File transfers at your own tempo.*

Syncopate copies a directory tree to another local disk with `rsync`, and shows
how the whole copy is going, however many times you interrupt it.

```bash
syncopate ~/work /mnt/projects/work
```

This copies the **contents** of `~/work` into `/mnt/projects/work`, which must
exist. Run the same command again to continue an interrupted copy, or to bring
the destination up to date weeks later.

| Option       | Effect                                                             |
|--------------|--------------------------------------------------------------------|
| `--delete`   | Also delete what the source no longer has, after showing it and asking |
| `--dry-run`  | Show what would change. Into a pipe or file, the complete list      |
| `--checksum` | Compare by contents, not size and date (reads both sides in full)   |
| `--yes`      | Accept deletions and warnings without asking, for scripts           |

Keys: `Space` or `p` pauses, `Ctrl+C` or `q` stops safely, `m` turns music on
and off, `r` changes its rhythm.

The music is for long copies: it speeds up and slows down with the transfer, and
falls silent when it stalls. The rhythms are clave, rock, disco, reggae, bossa
nova, swing and waltz. It is off until you press `m`, and plays through `pacat`
or `aplay`, whichever the system has. Over SSH, it sounds on the remote machine.

## Install

Syncopate needs Linux and rsync 3.1 or newer. On 64-bit Intel or AMD, download
the package for your system from the
[latest release](https://github.com/arturormk/syncopate/releases/latest) and
install it from the folder where you saved it:

```bash
# Debian, Ubuntu, Mint
sudo apt install ./syncopate_*_amd64.deb

# Fedora, RHEL, Rocky
sudo dnf install ./syncopate-*.x86_64.rpm
```

This also installs rsync if it is missing. The packages are not signed; the
release has their checksums in `SHA256SUMS`.

### Build from source

On other architectures, or to change it, you need Go (the version in `go.mod`):

```bash
git clone https://github.com/arturormk/syncopate.git
cd syncopate
./quickstart.sh
```

This builds `dist/syncopate`, offers to make a `.deb` and an `.rpm`, and offers
to install the one that suits your system. The `.deb` needs `dpkg-deb`; the
`.rpm` needs `rpmbuild` (`sudo apt install rpm`, or `rpm-build` on Fedora and
RHEL). Set `VERSION` and `MAINTAINER` in the environment to change what the
packages say.

By hand, without a package:

```bash
go build -o syncopate . && install -Dm755 syncopate ~/.local/bin/syncopate
go test ./...
```

Tested with rsync 3.2.7, 3.2.8 and 3.5.2.

## Reading the screen

- The **bar and the percentage** refer to the whole source. Blue was in the
  destination before this run, amber was copied by it.
- The **map** is the whole source, folder by folder, in blocks of equal size.
  It shows how much of each folder is done, not which of its files.
- **This run** is the actual workload: after a small change to 900 GB, the bar
  starts at 99% and this says how little there is to copy.
- **Completed** appears once the kernel has written everything to the disk, not
  when rsync ends, which can be gigabytes earlier.

## Safety

Syncopate refuses to start if:

- the destination is a device, a system directory, your home directory itself,
  or read-only;
- either directory is, or is inside, the other, also through links and bind mounts;
- either path belongs to an `/etc/fstab` disk that is not mounted;
- with `--delete`, the source is empty, or another disk is mounted inside the
  destination;
- another Syncopate is writing to the same destination.

It asks first if the destination is under `/mnt` or `/media` with no disk
mounted there, if space looks short, or if the filesystem can't keep Unix
attributes. rsync may delete at most as many items as you approved, and deletes
nothing if it had trouble reading the source.

## How it works

1. **Scan.** Syncopate measures the source while `rsync --dry-run` compares both
   sides. Total minus missing is what is already in place, so progress needs no
   saved state.
2. **Copy.** `rsync -aHAXS --numeric-ids` does all the writing. Syncopate reads
   its `--info=progress2` and `--out-format` output.
3. **Flush.** `syncfs` on the destination.

An interrupted file is kept in a `.syncopate-partial` directory next to its
destination. For local copies rsync ignores such files unless given
`--no-whole-file`, so Syncopate adds that when there is something to resume. The
kept part is reread and verified, not copied again.

## Good to know

- Without root, copied files belong to you. If some belong to others, Syncopate
  names them and says what you can do. Use `sudo` to keep their owners.
- After a power cut or `kill -9`, rsync may leave a temporary file called
  `.name.XXXXXX`, which it can't resume. `--delete` removes such files.
- If a file is deleted from the source while its copy is half done, its part in
  `.syncopate-partial` stays until you remove it.
- With `--checksum`, the workload shown is that of the quick comparison, and
  grows if the checksums reveal more.
- rsync's messages, if any, are also saved in `~/.local/state/syncopate/`.
- Exit status: 0 done; 1 failed or cancelled; 2 wrong usage or unsafe paths;
  23, 24, 25 finished but incomplete; 130 interrupted.

## Licence

MIT: see [LICENSE](LICENSE).
