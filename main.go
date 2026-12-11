// trai-sync: TRAi Sync, the TRA editor sync helper.
//
// An outside video editor keeps a local copy of a footage folder from TRAi Files (pull), and the
// editor's project folder goes back to TRAi Files (push). Each direction has one writer, and the
// helper never deletes a file on either side.
//
//	trai-sync setup <code>   set up this computer with the code from TRA Work (My Tasks)
//	trai-sync pull           download new and changed footage
//	trai-sync push           send new and changed project files
//	trai-sync watch          pull and push again and again, until Ctrl+C
//	trai-sync status         show the sync and what is on this computer
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var version = "dev"

const defaultServer = "https://share.theriot.agency"

type App struct {
	Out    io.Writer
	Err    io.Writer
	Home   string
	HTTP   *http.Client
	Now    func() time.Time
	Wait   func(int) time.Duration // the pause before a retry
	settle time.Duration          // a project file must be still this long before it goes
	workers int                   // parts of one file sent at the same time (default 4)
}

func (a *App) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *App) apiWait(n int) time.Duration {
	if a.Wait != nil {
		return a.Wait(n)
	}
	return defaultWait(n)
}

func (a *App) say(format string, args ...any) {
	fmt.Fprintf(a.Out, format+"\n", args...)
}

func userAgent() string {
	return "trai-sync/" + version + " (" + runtime.GOOS + "/" + runtime.GOARCH + ")"
}

func (a *App) apiFor(sc *SyncConfig) *API {
	server := sc.Server
	if server == "" {
		server = defaultServer
	}
	return &API{Base: server, Token: sc.Token, UA: userAgent(), HTTP: a.HTTP, Wait: a.Wait}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	home, err := homeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	app := &App{
		Out:    os.Stdout,
		Err:    os.Stderr,
		Home:   home,
		HTTP:   &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 2 * time.Minute, IdleConnTimeout: 90 * time.Second, MaxIdleConnsPerHost: 8}},
		settle: time.Minute,
	}
	os.Exit(app.run(ctx, os.Args[1:]))
}

const usage = `TRAi Sync %s: the TRA editor sync helper.

Usage:
  trai-sync setup <code> [--footage <folder>] [--project <folder>]
        Set up this computer. Get the code in TRA Work, on My Tasks.
  trai-sync pull      Download new and changed footage.
  trai-sync push      Send new and changed files of your project folder to TRA.
  trai-sync watch     Pull and push again and again. Stop with Ctrl+C.
  trai-sync status    Show your syncs and the two folders.
  trai-sync folders [--footage <folder>] [--project <folder>]
        Show or change the two folders.
  trai-sync forget    Remove a sync from this computer. Your files stay.
  trai-sync version

With more than one sync on this computer, add --sync <name>.
TRAi Sync never deletes a file, on your computer or at TRA.
`

func (a *App) run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprintf(a.Out, usage, version)
		return 2
	}
	var err error
	switch args[0] {
	case "setup":
		err = a.cmdSetup(ctx, args[1:])
	case "pull", "push", "watch", "sync":
		err = a.cmdTransfer(ctx, args[0], args[1:])
	case "status":
		err = a.cmdStatus(ctx, args[1:])
	case "folders":
		err = a.cmdFolders(args[1:])
	case "forget":
		err = a.cmdForget(args[1:])
	case "version", "--version", "-v":
		fmt.Fprintln(a.Out, "TRAi Sync", version)
	case "help", "--help", "-h":
		fmt.Fprintf(a.Out, usage, version)
	default:
		fmt.Fprintf(a.Err, "Unknown command %q.\n\n", args[0])
		fmt.Fprintf(a.Err, usage, version)
		return 2
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(a.Err, "Stopped. The next run continues from here.")
			return 130
		}
		fmt.Fprintln(a.Err, "Error:", err)
		return 1
	}
	return 0
}

// parseFlags lets the flags come before or after the other words.
func parseFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return rest, nil
		}
		rest = append(rest, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func expandHome(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(h, p[1:])
	}
	return filepath.Abs(p)
}

func checkFolders(footage, project string) error {
	if inside(footage, project) || inside(project, footage) {
		return errors.New("the footage folder and the project folder must be separate: one cannot be inside the other")
	}
	return nil
}

func (a *App) cmdSetup(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	footage := fs.String("footage", "", "")
	project := fs.String("project", "", "")
	name := fs.String("name", "", "")
	server := fs.String("server", defaultServer, "")
	rest, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("give the setup code from TRA Work: trai-sync setup XXXX-XXXX-XXXX")
	}
	if *name == "" {
		h, _ := os.Hostname()
		*name = h
	}
	api := &API{Base: *server, UA: userAgent(), HTTP: a.HTTP, Wait: a.Wait}
	r, err := api.Redeem(ctx, rest[0], *name, runtime.GOOS+"/"+runtime.GOARCH)
	if err != nil {
		return err
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	base := filepath.Join(userHome, "TRAi Sync", safeFolder(r.Sync.Title))
	sc := &SyncConfig{ID: r.Sync.ID, Title: r.Sync.Title, Editor: r.Sync.Editor, SendFolder: r.Sync.SendFolder, EndsAt: r.Sync.EndsAt,
		DeviceID: r.DeviceID, Token: r.Token, Server: *server,
		Footage: filepath.Join(base, "Footage"), Project: filepath.Join(base, "Project")}
	if *footage != "" {
		if sc.Footage, err = expandHome(*footage); err != nil {
			return err
		}
	}
	if *project != "" {
		if sc.Project, err = expandHome(*project); err != nil {
			return err
		}
	}
	if err := checkFolders(sc.Footage, sc.Project); err != nil {
		return err
	}
	for _, d := range []string{sc.Footage, sc.Project} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	cfg, err := loadConfig(a.Home)
	if err != nil {
		return err
	}
	kept := cfg.Syncs[:0]
	for _, s := range cfg.Syncs {
		if s.ID != sc.ID {
			kept = append(kept, s)
		}
	}
	cfg.Syncs = append(kept, sc)
	if err := cfg.save(a.Home); err != nil {
		return err
	}
	a.say("This computer is set up for %q.", sc.Title)
	a.say("  Footage from TRA goes to:   %s", sc.Footage)
	a.say("  Your project folder:        %s", sc.Project)
	a.say("  Files in the project folder go to TRA, in %q.", sc.SendFolder)
	if t, err := time.Parse(time.RFC3339, sc.EndsAt); err == nil {
		a.say("  The sync ends on %s.", t.Local().Format("2 January 2006"))
	}
	a.say("")
	a.say("Next: run  trai-sync pull  to download the footage, then  trai-sync watch  while you work.")
	a.say("To use other folders: trai-sync folders --footage <folder> --project <folder>")
	return nil
}

func (a *App) pickSync(sel string) (*Config, *SyncConfig, error) {
	cfg, err := loadConfig(a.Home)
	if err != nil {
		return nil, nil, err
	}
	sc, err := cfg.pick(sel)
	return cfg, sc, err
}

func (a *App) cmdTransfer(ctx context.Context, cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	sel := fs.String("sync", "", "")
	every := fs.Duration("every", time.Minute, "")
	pullEvery := fs.Duration("pull-every", 5*time.Minute, "")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	_, sc, err := a.pickSync(*sel)
	if err != nil {
		return err
	}
	lock, err := acquireLock(a.Home, sc.ID)
	if err != nil {
		return err
	}
	defer lock.Release()
	st, err := loadState(a.Home, sc.ID)
	if err != nil {
		return err
	}
	api := a.apiFor(sc)
	switch cmd {
	case "pull":
		return a.doPull(ctx, sc, st, api)
	case "push":
		return a.doPush(ctx, sc, st, api)
	case "sync":
		if err := a.doPull(ctx, sc, st, api); err != nil {
			return err
		}
		return a.doPush(ctx, sc, st, api)
	}
	// watch
	a.say("Watching %q. Footage: %s  Project: %s", sc.Title, sc.Footage, sc.Project)
	a.say("Stop with Ctrl+C.")
	var lastPull time.Time
	for {
		if time.Since(lastPull) >= *pullEvery {
			if err := a.doPull(ctx, sc, st, api); err != nil {
				if syncEnded(err) || ctx.Err() != nil {
					return err
				}
				a.say("Pull: %v (tries again later)", err)
			}
			lastPull = time.Now()
		}
		if err := a.doPush(ctx, sc, st, api); err != nil {
			if syncEnded(err) || ctx.Err() != nil {
				return err
			}
			a.say("Push: %v (tries again later)", err)
		}
		if err := sleepCtx(ctx, *every); err != nil {
			return err
		}
	}
}

func (a *App) doPull(ctx context.Context, sc *SyncConfig, st *State, api *API) error {
	rep, err := a.pull(ctx, sc, st, api)
	for _, g := range rep.Gone {
		a.say("  TRA removed %s from the footage. Your copy stays.", g)
	}
	if rep.Downloaded+rep.Moved+rep.Adopted+rep.Beside+rep.Failed > 0 {
		a.say("Pull: %d downloaded (%s), %d moved, %d already here, %d not complete.", rep.Downloaded, human(rep.Bytes), rep.Moved, rep.Unchanged+rep.Adopted, rep.Failed)
	}
	if rep.Beside > 0 {
		a.say("  %d new version(s) went beside a file that you changed, with \"(TRA <date>)\" in the name.", rep.Beside)
	}
	return err
}

func (a *App) doPush(ctx context.Context, sc *SyncConfig, st *State, api *API) error {
	rep, err := a.push(ctx, sc, st, api)
	if rep.Sent+rep.Failed+rep.Skipped > 0 {
		a.say("Push: %d sent (%s), %d not sent, %d left out.", rep.Sent, human(rep.Bytes), rep.Failed, rep.Skipped)
	}
	if rep.Waiting > 0 {
		a.say("  %d file(s) changed in the last minute; they go at the next run.", rep.Waiting)
	}
	return err
}

func (a *App) cmdStatus(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	cfg, err := loadConfig(a.Home)
	if err != nil {
		return err
	}
	if len(cfg.Syncs) == 0 {
		a.say("This computer is not set up. Get a setup code in TRA Work (My Tasks), then run: trai-sync setup <code>")
		return nil
	}
	for _, sc := range cfg.Syncs {
		a.say("%s  (%s)", sc.Title, sc.ID[:min(8, len(sc.ID))])
		s, err := a.apiFor(sc).Status(ctx)
		switch {
		case err == nil:
			a.say("  State: %s. Ends: %s. Sent to TRA so far: %d file(s), %s.", s.State, s.EndsAt, s.FilesSent, human(s.BytesSent))
		default:
			a.say("  The server says: %v", err)
		}
		a.say("  Footage: %s", sc.Footage)
		a.say("  Project: %s", sc.Project)
		if st, err := loadState(a.Home, sc.ID); err == nil {
			live := 0
			for _, p := range st.Pulled {
				if !p.Gone {
					live++
				}
			}
			a.say("  On this computer: %d footage file(s); %d project file(s) sent; %d upload(s) not complete.", live, len(st.Sent), len(st.Open))
			if st.LastPull != "" || st.LastPush != "" {
				a.say("  Last pull: %s. Last push: %s.", orNever(st.LastPull), orNever(st.LastPush))
			}
		}
	}
	return nil
}

func orNever(s string) string {
	if s == "" {
		return "never"
	}
	return s
}

func (a *App) cmdFolders(args []string) error {
	fs := flag.NewFlagSet("folders", flag.ContinueOnError)
	sel := fs.String("sync", "", "")
	footage := fs.String("footage", "", "")
	project := fs.String("project", "", "")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	cfg, sc, err := a.pickSync(*sel)
	if err != nil {
		return err
	}
	if *footage == "" && *project == "" {
		a.say("Footage: %s\nProject: %s", sc.Footage, sc.Project)
		return nil
	}
	f, p := sc.Footage, sc.Project
	if *footage != "" {
		if f, err = expandHome(*footage); err != nil {
			return err
		}
	}
	if *project != "" {
		if p, err = expandHome(*project); err != nil {
			return err
		}
	}
	if err := checkFolders(f, p); err != nil {
		return err
	}
	for _, d := range []string{f, p} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	sc.Footage, sc.Project = f, p
	if err := cfg.save(a.Home); err != nil {
		return err
	}
	a.say("Footage: %s\nProject: %s", sc.Footage, sc.Project)
	a.say("Files that are already in a folder stay where they are. The next pull fills the new footage folder.")
	return nil
}

func (a *App) cmdForget(args []string) error {
	fs := flag.NewFlagSet("forget", flag.ContinueOnError)
	sel := fs.String("sync", "", "")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	cfg, sc, err := a.pickSync(*sel)
	if err != nil {
		return err
	}
	kept := cfg.Syncs[:0]
	for _, s := range cfg.Syncs {
		if s != sc {
			kept = append(kept, s)
		}
	}
	cfg.Syncs = kept
	if err := cfg.save(a.Home); err != nil {
		return err
	}
	os.Remove(filepath.Join(a.Home, "state-"+sc.ID+".json"))
	a.say("Removed %q from this computer. Your footage and project files stay in their folders.", sc.Title)
	return nil
}
