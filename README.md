# gzsync

A TUI to review and run multiple rsyncs.

![gzsync](screenshot.png)

## Install

```sh
go install github.com/sergiza/gzsync@latest
mkdir -p ~/.config/gzsync && curl -o ~/.config/gzsync/config.toml \
  https://raw.githubusercontent.com/sergiza/gzsync/main/config.toml.example
```

<details>
<summary>Dependencies</summary>

- **required:** `rsync` 3.1+, `ssh` (for remote backups); the remote needs `rsync` 3.1+ and GNU `find`
- **optional:** `nvim` (edit), `difft` (side-by-side diffs), `ffmpeg` (audio/video), `poppler` (pdf), `file`, `md5sum`

</details>

## Config

`~/.config/gzsync/config.toml` is where you set up the tabs: each `[[hostname]]` entry is a tab, and only applies on the machine with that hostname, so one file can be shared across machines.

## Keybinds

| keep | |
|---|---|
| `h` `←` | keep **local** |
| `l` `→` | keep **remote** |
| `H` `shift+←` | keep ALL **local** |
| `L` `shift+→` | keep ALL **remote** |

| mark | |
|---|---|
| `⏎` `space` | mark / unmark |
| `A` | mark all |
| `s` | skip |

| apply | |
|---|---|
| `shift/ctrl/alt+⏎` | review marked |
| `y` | apply review |

| files | |
|---|---|
| `e` | edit (nvim -d) |
| `r` `R` | rescan tab / all |

| movement | |
|---|---|
| `j` `k` `↓` `↑` | move |
| `J` `K` `shift+↓` `shift+↑` | scroll diff |
| `ctrl+d` `ctrl+u` | half page |
| `{` `}` | scroll diff half page |
| `g` `G` | top / bottom |
| `tab` `shift+tab` | next / previous tab |
| `1-9` | go to tab |

| quit | |
|---|---|
| `q` | quit |
