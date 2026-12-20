// Command api syncs nostr notes from the configured relays into a PostgreSQL
// database at a fixed interval and serves them to the client through a REST
// API.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"amavis442/nostr-reader/internal/config"
	"amavis442/nostr-reader/internal/db"
	domain "amavis442/nostr-reader/internal/domain"
	"amavis442/nostr-reader/internal/http"
	wrapper "amavis442/nostr-reader/internal/nostr"

	"github.com/nbd-wtf/go-nostr"
)

const name = "nostr-reader"

const version = "0.1.1"

func getFireSignalsChannel() chan os.Signal {
	c := make(chan os.Signal, 1)
	signal.Notify(c,
		// https://www.gnu.org/software/libc/manual/html_node/Termination-Signals.html
		syscall.SIGTERM, // "the normal way to politely ask a program to terminate"
		syscall.SIGINT,  // Ctrl+C
		syscall.SIGQUIT, // Ctrl-\
		// syscall.SIGKILL, // "always fatal", "SIGKILL and SIGSTOP may not be caught by a program"
		syscall.SIGHUP, // "terminal is disconnected"
	)
	return c
}

// closeLogFile closes the log file and reports a failure on stderr, since the
// log itself can no longer be written to.
func closeLogFile(f *os.File) {
	if err := f.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "cannot close log file:", err)
	}
}

func main() {
	os.Exit(run())
}

// run starts the API and returns the exit code: 0 after -h, -version or
// -name, or when the server stops; 1 when the config cannot be loaded or the
// database cannot be prepared.
func run() int {
	logFile, err := os.OpenFile("log.txt", os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o666)
	if err != nil {
		panic(err)
	}
	mw := io.MultiWriter(os.Stdout, logFile)
	log.SetOutput(mw)
	logger := slog.New(slog.NewJSONHandler(mw, nil))
	slog.SetDefault(logger)
	defer closeLogFile(logFile)

	exitChan := getFireSignalsChannel()
	done := make(chan bool, 1)
	go func() {
		sig := <-exitChan
		fmt.Println(sig)
		done <- true
	}()

	go func() {
		<-done
		fmt.Println("Closing app")
		closeLogFile(logFile)
		os.Exit(0)
	}()

	devMode := false
	cleanStorage := false

	helpPtr := flag.Bool("h", false, "Show help dialog")
	modePtr := flag.Bool("dev", false, "Run in dev mode?")
	disableSyncPtr := flag.Bool("disable-sync", false, "Disable sync? can be handy to test swaggerui/api?")
	versionPtr := flag.Bool("version", false, "Show version")
	namePtr := flag.Bool("name", false, "Show exec name")
	syncIntervalPtr := flag.Int("sync", 5, "What is the time (in minutes) between sync of relays to local database?")
	cleanPtr := flag.Bool("clean", false, "Clean database after x days retention?")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: %s [OPTIONS] [name ...]\n", os.Args[0])
		flag.PrintDefaults()
	}

	flag.Parse()

	if *cleanPtr {
		cleanStorage = true
	}

	if *modePtr {
		devMode = true
	}

	if *helpPtr {
		flag.Usage()
		return 0
	}
	if *versionPtr {
		fmt.Println(version)
		return 0
	}

	if *namePtr {
		fmt.Println(name)
		return 0
	}

	slog.Info("Running in dev mode ", "mode", *modePtr)
	slog.Info("Cleaning database ", "cleanit", *cleanPtr)
	slog.Info("Sync interval is: " + strconv.Itoa(*syncIntervalPtr) + " minutes")

	cfg, err := config.LoadConfig()
	if err != nil {
		log.Println(err.Error())
		return 1
	}

	cfg.Interval = uint(*syncIntervalPtr)
	if cfg.Interval < 1 {
		slog.Info("Setting interval to 1 minute. This is the minimum")
		cfg.Interval = 1
	}

	if cfg.MaxNoteAge == nil {
		cfg.MaxNoteAge = &domain.MaxNoteAge{Days: 7}
	}

	slog.Info(fmt.Sprintf("Your public key is: %s", cfg.Nostr.PubKey))
	slog.Info(fmt.Sprintf("Your npub is: %s", cfg.Nostr.Npub))

	ctx := context.Background()
	var nostrWrapper wrapper.Wrapper

	nostrWrapper.SetConfig(cfg.Nostr)

	var st db.Storage
	st.SetEnvironment(cfg.Env)
	st.Pubkey = cfg.Nostr.PubKey

	err = st.Connect(ctx, cfg.Database) // Does not make a connection immediately but prepares so it does not yet know if the pg server is available.
	if err != nil {
		log.Println(err.Error())
		return 1
	}

	if cleanStorage {
		slog.Info(fmt.Sprintf("Cleaning database entries older then %d days.", st.DbConfig.Retention))
		_ = st.Clean(ctx)
	}
	relays := st.GetRelays(ctx)
	nostrWrapper.UpdateRelays(relays)

	var wg sync.WaitGroup

	intervalTimer := time.Duration(*syncIntervalPtr * 60)
	ticker := time.NewTicker(intervalTimer * time.Second)

	// Creating channel using make
	tickerChan := make(chan bool)

	go func() {
		for {
			select {
			case <-tickerChan:
				return
			// interval task
			case tm := <-ticker.C:
				slog.Info("The Current time is", "time", tm)
				wg.Add(1)
				go intervalTask(ctx, &wg, &st, &nostrWrapper, cfg.MaxNoteAge.Days, 120, *disableSyncPtr)
			}
		}
	}()

	var httpServer http.HTTPServer
	httpServer.DevMode = devMode
	httpServer.Server = cfg.Server
	httpServer.Database = &st
	httpServer.Nostr = &nostrWrapper
	httpServer.MaxNoteAge = cfg.MaxNoteAge

	httpServer.Start()

	wg.Wait()

	return 0
}

func intervalTask(ctx context.Context, wg *sync.WaitGroup, st *db.Storage, nostrWrapper *wrapper.Wrapper, maxAgeDays int, timeOut int, syncDisabled bool) {
	if syncDisabled {
		return
	}

	tOut := time.Duration(timeOut) * time.Second
	ctx, cancel := context.WithTimeout(ctx, tOut)
	defer func() {
		wg.Done()
		cancel()
	}()

	createdAt := st.GetLastTimeStamp(ctx)
	t := time.Unix(createdAt, 0)
	slog.Info(fmt.Sprint("TimeStamps: ", createdAt, t.UTC()))
	filter := nostrWrapper.GetEventData(createdAt, false)
	evs := nostrWrapper.GetEvents(ctx, filter)

	_, missingEventIDs, err := st.SaveEvents(ctx, evs, maxAgeDays) // notes older than maxAgeDays are ignored
	if err != nil {
		slog.Error(err.Error())
	}

	if len(missingEventIDs) > 0 {
		slog.Info("Sniping missing events...........")
		// need to try to get them
		filter = nostr.Filter{
			IDs: missingEventIDs,
		}
		evs := nostrWrapper.GetEvents(ctx, filter)

		_, _, err := st.SaveEvents(ctx, evs, maxAgeDays)
		if err != nil {
			log.Println(err)
		}
	}

	slog.Info("Done syncing")
}
