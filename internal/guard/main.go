package guard

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"
)

// Main is `vesta guard --parent PID [--grace D] [--parent-file PATH] [--started-fd N] -- ARGV...`; it returns the
// process's exit code. It is internal: only the local executor starts it.
func Main(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("vesta guard", flag.ContinueOnError)
	fs.SetOutput(stderr)
	parent := fs.Int("parent", 0, "pid whose exit stops the engine")
	grace := fs.Duration("grace", 30*time.Second, "time the engine gets after SIGTERM before it is killed")
	pfile := fs.String("parent-file", "", "file holding the pid to watch after SIGUSR1")
	sfd := fs.Int("started-fd", -1, "descriptor that receives the started line")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *parent <= 0 || fs.NArg() == 0 {
		fmt.Fprintln(stderr, "usage: vesta guard --parent PID [--grace D] -- ARGV...")
		return 2
	}
	o := Options{Parent: *parent, Grace: *grace, Argv: fs.Args(), ParentFile: *pfile}
	if *sfd >= 0 {
		f := os.NewFile(uintptr(*sfd), "started")
		defer f.Close()
		o.Started = f
	}
	code, err := Run(context.Background(), o)
	if err != nil {
		fmt.Fprintf(stderr, "vesta guard: %v\n", err)
	}
	return code
}
