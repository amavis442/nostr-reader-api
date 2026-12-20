package config

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"amavis442/nostr-reader/internal/db"
	domain "amavis442/nostr-reader/internal/domain"
	"amavis442/nostr-reader/internal/http"
	wrapper "amavis442/nostr-reader/internal/nostr"

	"github.com/nbd-wtf/go-nostr"
	"github.com/nbd-wtf/go-nostr/nip19"
)

// Config is the content of config.json: database, HTTP server and nostr
// settings, plus the sync interval in minutes and the maximum age of notes.
type Config struct {
	Database   *db.Config
	Server     *http.ServerConfig
	Env        string
	Interval   uint
	Nostr      *wrapper.WrapperConfig
	MaxNoteAge *domain.MaxNoteAge `json:"max_note_age"`
}

func configDir() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		dir, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, ".config"), nil
	default:
		return os.UserConfigDir()
	}
}

// readConfigFile reads config.json from dir, without following a path that
// leaves dir.
func readConfigFile(dir string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := root.Close(); err != nil {
			slog.Warn("cannot close config directory", "error", err.Error())
		}
	}()

	return root.ReadFile("config.json")
}

// LoadConfig reads nostr-reader/config.json from the user's config directory
// (~/.config on macOS, os.UserConfigDir elsewhere), creating that directory
// when it is missing. It derives the public key, nsec and npub from the
// configured private key, which may be given as hex or as an nsec. It exits
// the process when the file cannot be read or parsed, and when no private key
// is set; it returns an error when the directory cannot be created or an nsec
// cannot be decoded.
func LoadConfig() (*Config, error) {
	var cfg Config

	dir, err := configDir()
	if err != nil {
		return nil, err
	}
	dir = filepath.Join(dir, "nostr-reader")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}

	content, err := readConfigFile(dir)
	if err != nil {
		fmt.Println("Done", err)
		slog.Error("Error when opening file", "error", err.Error())
		os.Exit(1)
	}

	err = json.Unmarshal(content, &cfg)
	if err != nil {
		slog.Error("Error during Unmarshal()", "error", err.Error())
		os.Exit(1)
	}

	if cfg.Nostr.PrivateKey == "" {
		slog.Info("You need to add your private key. This key will never be transmitted and stays local")
		os.Exit(0)
	}

	var pubKey string

	if strings.HasPrefix(cfg.Nostr.PrivateKey, "nsec") {
		if _, s, err := nip19.Decode(cfg.Nostr.PrivateKey); err == nil {
			if pubKey, err = nostr.GetPublicKey(s.(string)); err != nil {
				return nil, err
			}
		} else {
			return nil, err
		}
	} else {
		pubKey, _ = nostr.GetPublicKey(cfg.Nostr.PrivateKey)
	}

	cfg.Nostr.PubKey = pubKey
	cfg.Nostr.Nsec, _ = nip19.EncodePrivateKey(cfg.Nostr.PrivateKey)
	cfg.Nostr.Npub, _ = nip19.EncodePublicKey(pubKey)

	return &cfg, nil
}
