# An Attempt runs in a jail and its repo is fetched by url

Status: accepted

An Attempt's tree is a shallow clone of the Exercise's parent with no remote, no reflog and no `FETCH_HEAD`, so the
merge is not in it. But the Harness ran as the owner, with the owner's filesystem: its tools could `cat` the Exercise's
real repo, which holds the fix, another clone of it, the Cookbook (every Exercise's reference diff) or Vesta's own
state, and the check that grades the Attempt runs the candidate's code the same way. A model that does that solves the
task by reading the answer (issue #70). The Exercise also named its repo by `repo.path`, an absolute path on the Host
that built the Exam, so an Exam ran only there. Decided:

- **On Linux, the Harness, the Exercise's setup and the check run under bubblewrap.** `bwrap` mounts the whole
  filesystem read-only, then puts empty directories over the home directory, `/tmp`, `/var/tmp`, `/run` (the user's
  runtime directory, the Docker and Berth sockets), the `XDG_*` directories when they are set, Vesta's config, state and
  data directories, the Exercise's repo and its cached clone. It shows again, read-only, what the processes need to
  run: each `PATH` directory under a hidden one (the parent of a `bin` directory, so a prefix keeps its `lib`), the
  install directory of each program linked from one, the Harness's own binary, `GOROOT`, `GOPATH` and `GOMODCACHE`,
  and the directory `/etc/resolv.conf` links to; and read-write only the Attempt's own directory and the Go build
  cache. It never shows again a directory that holds the home directory or a secret, or one inside a secret. A new PID
  namespace with its own `/proc` keeps the jail from reaching the owner's files through `/proc/PID/root` or `cwd` of a
  process outside it, and a fresh `/dev`. `HOME` and `TMPDIR` are directories inside the Attempt's own.
- **No jail, no Attempt.** A Linux Host without `bwrap`, or where it cannot make a user namespace, refuses an Attempt
  and a check with what to do: install bubblewrap, and on Ubuntu 23.10 and later, where AppArmor restricts unprivileged
  user namespaces, allow `bwrap` an AppArmor profile or lift the restriction. Grading an Attempt outside a jail would make
  its report evidence of nothing, so there is no switch to run without it.
- **On a Mac there is no jail yet.** Attempts and checks run as before, able to read whatever the owner can; the docs
  say so. `sandbox-exec` could build one, but its profile language is deprecated and nothing here can test it on a
  real Mac.
- **An Exercise's repo is found by path, else fetched by url.** `repo.path` stays (it is where the Exam was built,
  and old Exams keep their hash), and `repo.url` is the origin the builder already records. An Attempt and a check use
  `repo.path` when it is a repository on this Host that holds the parent commit; otherwise they fetch that commit from
  `repo.url` into `exam-repos/cache/NAME-HASH.git` under Vesta's data directory, under a ref of its own so it survives a
  gc, and keep it. A server that refuses a commit by id gets a fetch of every branch. An Exercise with neither fails with
  both named. The jail hides the path, the url when it is a local path, and the cache.

## Considered options

- **Report the Attempts whose tool calls name `repo.path`** (the cheap option in #70). It catches the obvious case
  only: another clone, a relative path, the Cookbook or a process's `/proc` entry go unseen, and the check's code is not
  a tool call.
- **Our own namespaces from Go** (re-exec of `vesta` into a user and mount namespace, or Landlock rules). No dependency,
  but it is the same kernel feature bubblewrap uses, so Ubuntu's restriction applies to it as well, and the mount and
  capability work is code bubblewrap has already got right. Landlock needs no namespace, but it does not stop a connect
  to a unix socket (the control socket, Docker's) before recent kernels.
- **A container per Attempt.** The strongest wall, but it needs the Harness and every toolchain inside an image, and
  Docker on the Host; the Attempts would no longer run the owner's real Harness.
- **Drop `repo.path` for `repo.url`.** It would change every Exercise file, so every frozen Exam's hash, and make an
  Attempt on the building Host fetch what it already has.

## Consequences

- Linux Hosts that run Exams need `bwrap`; the tests of `internal/exam` too (CI installs it and lifts Ubuntu's
  restriction).
- The network rule is unchanged: by default the proxy variables point at a closed port and only the endpoint is
  exempt, so a tool that ignores proxies is not stopped. The jail is about files.
- A toolchain installed under the home directory and not reached through `PATH` or the Go variables is not in the jail.
