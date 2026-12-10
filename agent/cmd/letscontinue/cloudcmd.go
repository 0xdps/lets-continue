package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/cloud"
	"github.com/0xdps/lets-continue/agent/internal/config"
	"github.com/0xdps/lets-continue/agent/internal/crypt"
	"github.com/0xdps/lets-continue/agent/internal/ingest"
	"github.com/0xdps/lets-continue/agent/internal/store"
	"github.com/0xdps/lets-continue/agent/internal/syncer"
)

const defaultWeb = "https://letscontinue.app"

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func serverURL(flagValue string) string {
	switch {
	case flagValue != "":
		return flagValue
	case os.Getenv("LC_SERVER") != "":
		return os.Getenv("LC_SERVER")
	}
	return config.DefaultServer
}

// ---- link ----

// linkOptions are the inputs of a link, shared by "letscontinue link" and "letscontinue api link".
type linkOptions struct {
	server, web, label, recovery string
	relink                       bool
}

// linkUI is how a link talks to the person: the terminal for "letscontinue link", JSON events for the extension.
type linkUI struct {
	code     func(url, code string, expires time.Time)
	waiting  func()
	approved func()
	// askRecovery returns the recovery key. prev is why the last one was refused, or nil.
	askRecovery func(prev error) (string, error)
}

type linkResult struct {
	already  bool
	userID   string
	deviceID string
	server   string
	recovery string // set only when this link created the account key
}

func linkFlags(fs *flag.FlagSet, o *linkOptions) {
	fs.StringVar(&o.server, "server", "", "sync server (default "+config.DefaultServer+", or $LC_SERVER)")
	fs.StringVar(&o.web, "web", "", "web site that approves the link (default "+defaultWeb+", or $LC_WEB)")
	fs.StringVar(&o.label, "label", "", "name for this machine (default: its host name)")
	fs.StringVar(&o.recovery, "recovery-key", "", "recovery key, when the account already has one")
	fs.BoolVar(&o.relink, "relink", false, "link again even if this machine is already linked")
}

func webURL(flagValue string) string {
	switch {
	case flagValue != "":
		return flagValue
	case os.Getenv("LC_WEB") != "":
		return os.Getenv("LC_WEB")
	}
	return defaultWeb
}

var errLinkExpired = errors.New("the link code expired; start linking again")

func linkMachine(ctx context.Context, o linkOptions, ui linkUI) (linkResult, error) {
	home, err := openHome()
	if err != nil {
		return linkResult{}, err
	}
	if existing, err := config.LoadCloud(home); err != nil {
		return linkResult{}, err
	} else if existing != nil && !o.relink {
		return linkResult{already: true, userID: existing.UserID, deviceID: existing.DeviceID, server: existing.Server}, nil
	}
	device, err := config.LoadDevice(home)
	if err != nil {
		return linkResult{}, err
	}
	label := o.label
	if label == "" {
		label = device.Label
	}
	base := serverURL(o.server)
	if err := cloud.CheckServer(base); err != nil {
		return linkResult{}, err
	}

	var secretRaw [32]byte
	if _, err := rand.Read(secretRaw[:]); err != nil {
		return linkResult{}, err
	}
	secret := hex.EncodeToString(secretRaw[:])
	hash := sha256.Sum256([]byte(secret))

	ctx, cancel := context.WithTimeout(ctx, 11*time.Minute)
	defer cancel()
	client := cloud.New(base, "")
	info, err := client.LinkStart(ctx, device.ID, label, hex.EncodeToString(hash[:]))
	if err != nil {
		return linkResult{}, fmt.Errorf("could not reach %s: %w", base, err)
	}
	expires, _ := time.Parse(time.RFC3339Nano, info.ExpiresAt)
	ui.code(fmt.Sprintf("%s/link?code=%s", strings.TrimRight(webURL(o.web), "/"), info.UserCode), info.UserCode, expires)
	for {
		select {
		case <-ctx.Done():
			return linkResult{}, errLinkExpired
		case <-time.After(2 * time.Second):
		}
		status, err := client.LinkPoll(ctx, info.LinkID)
		if err != nil {
			if cloud.Retryable(err) {
				continue
			}
			return linkResult{}, err
		}
		if status == "approved" {
			break
		}
		if status == "expired" {
			return linkResult{}, errLinkExpired
		}
		ui.waiting()
	}
	ui.approved()

	client.Secret = secret
	me, err := client.Me(ctx)
	if err != nil {
		return linkResult{}, err
	}
	key, created, err := settleKey(ctx, home, client, me, o.recovery, ui.askRecovery)
	if err != nil {
		return linkResult{}, err
	}
	if err := config.SaveCloud(home, config.Cloud{Server: base, DeviceID: device.ID, Secret: secret, UserID: me.UserID, LinkedAt: time.Now().UTC()}); err != nil {
		return linkResult{}, err
	}
	res := linkResult{userID: me.UserID, deviceID: device.ID, server: base}
	if created {
		res.recovery = key.Recovery()
	}
	return res, nil
}

func runLink(args []string) int {
	fs := flag.NewFlagSet("link", flag.ContinueOnError)
	var o linkOptions
	linkFlags(fs, &o)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	reader := bufio.NewReader(os.Stdin)
	res, err := linkMachine(context.Background(), o, linkUI{
		code: func(url, code string, _ time.Time) {
			fmt.Printf("To link this machine, open:\n\n    %s\n\nand sign in. The code is %s and expires in 10 minutes.\n\nWaiting for approval", url, code)
		},
		waiting:  func() { fmt.Print(".") },
		approved: func() { fmt.Println(" approved") },
		askRecovery: func(prev error) (string, error) {
			if prev != nil {
				fmt.Println(prev)
			}
			if !isTerminal(os.Stdin) {
				return "", errors.New("this account already has a key. Pass it with --recovery-key")
			}
			fmt.Print("This account already has an encryption key. Enter its recovery key: ")
			line, err := reader.ReadString('\n')
			if err != nil && line == "" {
				return "", errors.New("no recovery key entered")
			}
			return line, nil
		},
	})
	if err != nil {
		fmt.Println()
		return fail(err)
	}
	if res.already {
		fmt.Printf("this machine is already linked (device %s). Use --relink to link again\n", res.deviceID)
		return 0
	}
	fmt.Printf("linked as %s (device %s)\n", res.userID, res.deviceID)
	if res.recovery != "" {
		fmt.Printf(`
This is the first machine on this account, so a new encryption key was created.
Your chats are encrypted with it before they leave this machine. LetsContinue
cannot read them and cannot recover the key for you.

    RECOVERY KEY   %s

Write it down somewhere safe. You need it to link another machine. Lose it and
every linked machine, and the synced chats are gone for good. Show it again
later on a linked machine with: letscontinue key show
`, res.recovery)
	}
	fmt.Println("\nThe background agent syncs every 30 seconds. To sync now: letscontinue sync")
	return 0
}

// errNeedRecovery means the account has a key, this machine does not, and none was given.
var errNeedRecovery = errors.New("this account already has an encryption key: enter its recovery key")

// settleKey makes sure this machine ends up with the account key, creating it on the first
// machine and asking for the recovery key on later ones.
func settleKey(ctx context.Context, home string, client *cloud.Client, me cloud.Me, recovery string, ask func(prev error) (string, error)) (crypt.Key, bool, error) {
	local, haveLocal, err := config.LoadKey(home)
	if err != nil {
		return crypt.Key{}, false, err
	}
	var check []byte
	if me.KeyCheck != nil {
		if check, err = base64.StdEncoding.DecodeString(*me.KeyCheck); err != nil {
			return crypt.Key{}, false, errors.New("the server's key check is damaged")
		}
		// A newer LetsContinue set up this account's key. Without this, the right recovery key
		// would be refused as wrong.
		if crypt.IsNewerFormat(check) {
			return crypt.Key{}, false, fmt.Errorf("your account was set up by a newer version of LetsContinue (%w)", crypt.ErrNewerFormat)
		}
	}
	switch {
	case haveLocal && check != nil:
		if !local.VerifyKeyCheck(check) {
			return crypt.Key{}, false, errors.New("the key on this machine does not match this account's key. Remove ~/.lc/key and link again with the right recovery key")
		}
		return local, false, nil
	case haveLocal:
		blob, err := local.KeyCheck()
		if err != nil {
			return crypt.Key{}, false, err
		}
		if err := client.PutKeyCheck(ctx, base64.StdEncoding.EncodeToString(blob)); err != nil {
			return crypt.Key{}, false, err
		}
		return local, false, nil
	case check == nil:
		key, err := crypt.NewKey()
		if err != nil {
			return crypt.Key{}, false, err
		}
		blob, err := key.KeyCheck()
		if err != nil {
			return crypt.Key{}, false, err
		}
		err = client.PutKeyCheck(ctx, base64.StdEncoding.EncodeToString(blob))
		var apiErr *cloud.Error
		if errors.As(err, &apiErr) && apiErr.Status == 409 {
			// Another machine created the key a moment ago. Fetch its check and ask for the key.
			if me, err = client.Me(ctx); err != nil {
				return crypt.Key{}, false, err
			}
			return settleKey(ctx, home, client, me, recovery, ask)
		}
		if err != nil {
			return crypt.Key{}, false, err
		}
		if err := config.SaveKey(home, key); err != nil {
			return crypt.Key{}, false, err
		}
		return key, true, nil
	}
	// The account has a key and this machine does not.
	input := recovery
	var prev error
	for attempt := 0; attempt < 3; attempt++ {
		if input == "" {
			if ask == nil {
				return crypt.Key{}, false, errNeedRecovery
			}
			if input, err = ask(prev); err != nil {
				return crypt.Key{}, false, err
			}
		}
		key, err := crypt.ParseRecovery(input)
		if err == nil && !key.VerifyKeyCheck(check) {
			err = errors.New("that recovery key belongs to a different account")
		}
		if err == nil {
			if err := config.SaveKey(home, key); err != nil {
				return crypt.Key{}, false, err
			}
			return key, false, nil
		}
		if recovery != "" {
			return crypt.Key{}, false, err
		}
		prev, input = err, ""
	}
	return crypt.Key{}, false, errors.New("too many wrong recovery keys")
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, err)
	return 1
}

func runUnlink(args []string) int {
	fs := flag.NewFlagSet("unlink", flag.ContinueOnError)
	forgetKey := fs.Bool("forget-key", false, "also delete the account key from this machine (you will need the recovery key to link again)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	home, err := openHome()
	if err != nil {
		return fail(err)
	}
	c, err := config.LoadCloud(home)
	if err != nil {
		return fail(err)
	}
	if c == nil {
		fmt.Println("this machine is not linked")
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := cloud.New(c.Server, c.Secret).RevokeDevice(ctx, c.DeviceID); err != nil && !errors.Is(err, cloud.ErrUnauthorized) {
		fmt.Fprintf(os.Stderr, "warning: could not tell the server (%v); this machine is unlinked locally only\n", err)
	}
	if err := config.ClearCloud(home, *forgetKey); err != nil {
		return fail(err)
	}
	fmt.Println("unlinked. Chats already on this machine stay here")
	if !*forgetKey {
		fmt.Println("The account key is still stored here. Remove it with: letscontinue unlink --forget-key")
	}
	return 0
}

// ---- key, devices ----

func runKey(args []string) int {
	if len(args) != 1 || args[0] != "show" {
		fmt.Fprintln(os.Stderr, "usage: letscontinue key show")
		return 2
	}
	home, err := openHome()
	if err != nil {
		return fail(err)
	}
	key, ok, err := config.LoadKey(home)
	if err != nil {
		return fail(err)
	}
	if !ok {
		return fail(errors.New("this machine has no account key. Link it first with: letscontinue link"))
	}
	fmt.Println(key.Recovery())
	return 0
}

type linkedEnv struct {
	home   string
	st     *store.Store
	cfg    config.Config
	cloud  *config.Cloud
	engine *syncer.Engine
}

func (l *linkedEnv) close() { l.st.Close() }

// openLinked opens the store and the sync engine. It fails if this machine is not linked.
func openLinked(log io.Writer) (*linkedEnv, error) {
	home, st, cfg, err := openStore()
	if err != nil {
		return nil, err
	}
	c, err := config.LoadCloud(home)
	if err != nil || c == nil {
		st.Close()
		if err == nil {
			err = errors.New("this machine is not linked. Run: letscontinue link")
		}
		return nil, err
	}
	key, ok, err := config.LoadKey(home)
	if err != nil || !ok {
		st.Close()
		if err == nil {
			err = errors.New("the account key is missing from this machine. Link again with: letscontinue link --relink")
		}
		return nil, err
	}
	return &linkedEnv{home: home, st: st, cfg: cfg, cloud: c, engine: newEngine(home, st, cfg, c, key, log)}, nil
}

func newEngine(home string, st *store.Store, cfg config.Config, c *config.Cloud, key crypt.Key, log io.Writer) *syncer.Engine {
	return &syncer.Engine{
		Store: st, Client: cloud.New(c.Server, c.Secret), Key: key, DeviceID: c.DeviceID, ArtifactsDir: config.ArtifactsDir(home),
		QuietFor:         time.Duration(cfg.ArtifactQuietSeconds) * time.Second,
		MaxArtifactBytes: int64(cfg.MaxArtifactMB) << 20,
		SyncClaudeCode:   cfg.CaptureClaudeCode,
		Log:              log,
	}
}

func runDevices(args []string) int {
	l, err := openLinked(os.Stderr)
	if err != nil {
		return fail(err)
	}
	defer l.close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if len(args) == 2 && args[0] == "revoke" {
		if err := l.engine.Client.RevokeDevice(ctx, args[1]); err != nil {
			return fail(err)
		}
		fmt.Printf("revoked %s. It can no longer sync.\n", args[1])
		fmt.Println("Note: it keeps what it already downloaded, and still holds the account key. Rotating the key is not supported yet.")
		return 0
	}
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "usage: letscontinue devices [revoke <device-id>]")
		return 2
	}
	devices, current, err := l.engine.Client.Devices(ctx)
	if err != nil {
		return fail(err)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "DEVICE\tNAME\tLAST SEEN\tSTATE")
	for _, d := range devices {
		seen, state := "never", "active"
		if d.LastSeenAt != nil {
			if t, err := time.Parse(time.RFC3339Nano, *d.LastSeenAt); err == nil {
				seen = t.Local().Format("2006-01-02 15:04")
			}
		}
		if d.RevokedAt != nil {
			state = "revoked"
		}
		if d.ID == current {
			state += " (this machine)"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", d.ID, d.Label, seen, state)
	}
	w.Flush()
	return 0
}

// ---- push, pull, sync ----

// refreshLocal brings the local store up to date before syncing: hook events, then native chats.
func refreshLocal(ctx context.Context, l *linkedEnv) {
	if _, err := ingest.Once(ctx, l.home, l.cfg, l.st, io.Discard); err != nil {
		fmt.Fprintf(os.Stderr, "warning: ingest: %v\n", err)
	}
	c := newCapturer(l.home, l.st, l.cfg, io.Discard)
	c.Now = func() time.Time { return time.Now().Add(time.Hour) }
	assignProjects(ctx, l.st)
	c.Once(ctx)
}

func runSyncCmd(mode string, args []string) int {
	fs := flag.NewFlagSet(mode, flag.ContinueOnError)
	all := fs.Bool("all", false, "download every remote chat now instead of when you continue it")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	l, err := openLinked(os.Stderr)
	if err != nil {
		return fail(err)
	}
	defer l.close()
	ctx := context.Background()
	if mode != "pull" {
		refreshLocal(ctx, l)
	}
	var rep syncer.Report
	switch mode {
	case "push":
		for _, step := range []func(context.Context, *syncer.Report) error{l.engine.PushEvents, l.engine.PushArtifacts} {
			if err := step(ctx, &rep); err != nil {
				rep.Errors = append(rep.Errors, err)
				break
			}
		}
	case "pull":
		for _, step := range []func(context.Context, *syncer.Report) error{l.engine.PullEvents, l.engine.PullArtifacts} {
			if err := step(ctx, &rep); err != nil {
				rep.Errors = append(rep.Errors, err)
				break
			}
		}
	default:
		rep = l.engine.Run(ctx)
	}
	recordSync(ctx, l.st, rep)
	printReport(rep, mode)
	if *all && mode != "push" {
		downloadAll(ctx, l)
	}
	if rep.Err() != nil {
		return 1
	}
	return 0
}

func downloadAll(ctx context.Context, l *linkedEnv) {
	remote, err := l.st.RemoteArtifacts(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	n := 0
	for _, r := range remote {
		if _, err := l.engine.Download(ctx, r); err != nil {
			fmt.Fprintf(os.Stderr, "could not download %q: %v\n", r.Title, err)
			continue
		}
		n++
	}
	fmt.Printf("downloaded %d chats\n", n)
}

func recordSync(ctx context.Context, st *store.Store, rep syncer.Report) {
	if rep.Pulled {
		_ = st.SetState(ctx, stateHeldForUpdate, strconv.Itoa(rep.NewerFormat))
	}
	if err := rep.Err(); err != nil {
		_ = st.SetState(ctx, "last_sync_error", err.Error())
		return
	}
	_ = st.SetState(ctx, "last_sync_at", time.Now().UTC().Format(time.RFC3339))
	_ = st.SetState(ctx, "last_sync_error", "")
}

func printReport(rep syncer.Report, mode string) {
	if mode != "pull" {
		fmt.Printf("uploaded:   %d events, %d chats\n", rep.EventsPushed, rep.ArtifactsPushed)
	}
	if mode != "push" {
		fmt.Printf("downloaded: %d events; %d chats available from the cloud\n", rep.EventsPulled, rep.RemoteChats)
	}
	if rep.ArtifactsWaiting > 0 {
		fmt.Printf("waiting:    %d chats changed recently and will upload once quiet\n", rep.ArtifactsWaiting)
	}
	for _, title := range rep.ArtifactsTooLarge {
		fmt.Printf("skipped:    %q is larger than maxArtifactMB and was not uploaded\n", title)
	}
	if rep.BadBatches > 0 {
		fmt.Printf("unreadable: %d items could not be decrypted (wrong key, or altered on the server)\n", rep.BadBatches)
	}
	if rep.NewerFormat > 0 {
		fmt.Printf("held back:  %d items were saved by a newer LetsContinue on another computer. Update LetsContinue here to get them.\n", rep.NewerFormat)
	}
	for _, err := range rep.Errors {
		fmt.Fprintf(os.Stderr, "error:      %v\n", err)
	}
}
