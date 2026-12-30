// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gofrs/flock"
	"github.com/mudler/LocalAI/core/config"
	localhttp "github.com/mudler/LocalAI/core/http"
	"github.com/mudler/LocalAI/core/services/replication"
	"github.com/mudler/LocalAI/pkg/fsperm"
	"github.com/mudler/xlog"
)

type ReplicationCMD struct {
	Init     ReplicaInit     `cmd:"" help:"Generate a private pairing token file, once per primary and receiver"`
	Serve    ReplicaServe    `cmd:"" help:"Run a passive replication receiver without starting application workers"`
	Snapshot ReplicaSnapshot `cmd:"" help:"Send a one-time file and database snapshot to the receiver"`
	List     ReplicaList     `cmd:"" help:"List local recovery points"`
	Restore  ReplicaRestore  `cmd:"" help:"Rehearse a restore into a new directory without running any recovered code"`
	Verify   ReplicaVerify   `cmd:"" help:"Rehash a stored recovery point and check its databases and attachments"`
	Pin      ReplicaPin      `cmd:"" help:"Keep a recovery point through expiration"`
	Prune    ReplicaPrune    `cmd:"" help:"Expire old history and reclaim unused chunks"`
}

type ReplicaInit struct {
	TokenFile string `type:"path" required:"" help:"New secret file to copy privately to the other instance"`
}

func (c *ReplicaInit) Run() error {
	f, err := os.OpenFile(c.TokenFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err = fsperm.Restrict(c.TokenFile); err != nil {
		return err
	}
	var key [32]byte
	if _, err = rand.Read(key[:]); err != nil {
		return err
	}
	if _, err = fmt.Fprintln(f, hex.EncodeToString(key[:])); err != nil {
		return err
	}
	return f.Sync()
}

type ReplicaRoot struct {
	Root string `type:"path" required:"" help:"Private receiver directory for this primary"`
}

type ReplicaServe struct {
	ReplicaRoot
	Listen           string `default:"127.0.0.1:9097" help:"Receiver address. Non-loopback listeners require TLS"`
	TokenFile        string `type:"existingfile" required:"" help:"Pairing token file"`
	TLSCert          string `name:"tls-cert" type:"existingfile" help:"TLS certificate chain"`
	TLSKey           string `name:"tls-key" type:"existingfile" help:"TLS private key"`
	MinimumDays      int    `default:"7" help:"Receiver retention floor in days"`
	PrimaryURL       string `name:"primary-url" help:"Forward application requests, including inference, to this trusted primary"`
	CatalogTokenFile string `name:"catalog-token-file" type:"existingfile" help:"Separate read-only token for the local model catalog"`
}

func (c *ReplicaRoot) open(days int) (*replication.Store, func(), error) {
	store, err := replication.OpenStore(c.Root, days)
	if err != nil {
		return nil, nil, err
	}
	if err := store.RegisterValidator(replication.ConfigurationFormat, 1, replication.ValidateFunc(validateReplicaSettings)); err != nil {
		return nil, nil, err
	}
	lock := flock.New(filepath.Join(c.Root, "receiver.lock"))
	ok, err := lock.TryLock()
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, errors.New("stop the replication receiver before modifying its store offline")
	}
	return store, func() { _ = lock.Unlock() }, nil
}

func validateReplicaSettings(_ context.Context, _ replication.Manifest, files fs.FS) error {
	b, err := fs.ReadFile(files, "configuration/runtime_settings.json")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var settings config.RuntimeSettings
	return json.Unmarshal(b, &settings)
}

func (c *ReplicaServe) Run() error {
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return err
	}
	if (c.TLSCert == "") != (c.TLSKey == "") || (c.TLSCert == "" && !net.ParseIP(host).IsLoopback()) {
		return errors.New("provide --tls-cert and --tls-key or listen on an IP loopback address")
	}
	token, err := replication.ReadToken(c.TokenFile)
	if err != nil {
		return err
	}
	store, release, err := c.open(c.MinimumDays)
	if err != nil {
		return err
	}
	defer release()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var catalog string
	if c.CatalogTokenFile != "" {
		catalog, err = replication.ReadToken(c.CatalogTokenFile)
		if err != nil {
			return err
		}
	}
	handler, err := localhttp.ReplicaHandler(store, token, catalog, c.PrimaryURL)
	if err != nil {
		return err
	}
	server := &http.Server{Addr: c.Listen, Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 60 * time.Second, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	done := make(chan error, 1)
	go func() {
		if c.TLSCert != "" {
			done <- server.ListenAndServeTLS(c.TLSCert, c.TLSKey)
		} else {
			done <- server.ListenAndServe()
		}
	}()
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	xlog.Info("starting passive LocalAI replica", "listen", c.Listen)
	for {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			return server.Shutdown(shutdown)
		case <-tick.C:
			if err := store.Prune(ctx); err != nil {
				xlog.Error("cannot prune replica", "error", err)
			}
		}
	}
}

type ReplicaSnapshot struct {
	Addons        string `type:"existingdir" help:"Override the add-on owner directory"`
	URL           string `name:"url" required:"" help:"Trusted receiver URL"`
	TokenFile     string `type:"existingfile" required:"" help:"Pairing token file"`
	Uploads       string `type:"existingdir" help:"Upload directory outside the data path"`
	Collections   string `type:"existingdir" help:"Override the collections state directory"`
	CollectionDB  string `name:"collection-db" type:"existingdir" help:"Override the collection database directory"`
	Database      string `type:"existingfile" help:"Explicit SQLite account database file"`
	DataPath      string `type:"existingdir" required:"" help:"Source data directory"`
	Configuration string `type:"existingdir" help:"Configuration directory"`
	Content       string `type:"existingdir" help:"Generated content directory"`
	Models        string `type:"existingdir" help:"Model directory"`
	Backends      string `type:"existingdir" help:"Backend directory"`
	Policies      string `type:"existingfile" help:"Optional JSON map of dataset IDs to replication policies"`
}

func (c *ReplicaSnapshot) Run() error {
	peer, err := replication.NewPeer(c.URL, c.TokenFile)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "localai-snapshot-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	local := replication.Local{
		TokenFile: c.TokenFile, Data: c.DataPath, Uploads: c.Uploads, Addons: c.Addons,
		Collections: c.Collections, CollectionDB: c.CollectionDB, Database: c.Database,
		Configuration: c.Configuration, Content: c.Content, Models: c.Models, Backends: c.Backends,
	}
	coord, err := replication.New(tmp, peer, local.Providers)
	if err != nil {
		return err
	}
	st := coord.Status()
	st.Settings.Enabled = true
	if c.Policies != "" {
		raw, err := os.ReadFile(c.Policies)
		if err != nil {
			return err
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(&st.Settings.Policies); err != nil {
			return err
		}
		if decoder.Decode(new(any)) != io.EOF {
			return errors.New("expected one replication policy map")
		}
	}
	if err := coord.Configure(st.Settings, st.Revision); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	err = coord.Sync(ctx)
	for _, row := range coord.Status().Datasets {
		if row.Policy.Mode == replication.Off {
			continue
		}
		if row.LastError != "" {
			fmt.Printf("%s: %s\n", row.ID, row.LastError)
		} else if r := row.Receipt; r != nil {
			fmt.Printf("%s %s files=%d referenced=%d sent=%d skipped-links=%d\n", row.ID, r.ID, r.Files, r.References, row.Sent, r.SkippedLinks)
		}
	}
	return err
}

type ReplicaList struct {
	ReplicaRoot
	Current bool   `help:"Print the published recovery set instead of individual point history"`
	Dataset string `help:"Limit to one dataset"`
}

func (c *ReplicaList) Run() error {
	s, err := replication.OpenStore(c.Root, 0)
	if err != nil {
		return err
	}
	if c.Current {
		if c.Dataset != "" {
			return errors.New("choose either --current or --dataset")
		}
		set, err := s.Current(context.Background())
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(set)
	}
	history, err := s.History(context.Background(), c.Dataset)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(history)
}

type ReplicaRestore struct {
	ReplicaRoot
	Into  string   `type:"path" required:"" help:"New output directory"`
	Point []string `sep:"none" help:"Dataset or dataset=receipt, repeat for dependencies. Default is the last published recovery set"`
}

func (c *ReplicaRestore) Run() error {
	s, release, err := c.open(0)
	if err != nil {
		return err
	}
	defer release()
	selection := map[string]string{}
	for _, p := range c.Point {
		id, receipt, explicit := strings.Cut(p, "=")
		if id == "" || explicit && receipt == "" {
			return errors.New("expected a dataset or dataset=receipt")
		}
		if _, dup := selection[id]; dup {
			return errors.New("duplicate dataset")
		}
		selection[id] = receipt
	}
	return s.Restore(context.Background(), c.Into, selection)
}

type ReplicaPoint struct {
	ReplicaRoot
	Dataset string `required:"" help:"Dataset ID"`
	ID      string `help:"Receipt ID, defaults to latest"`
}
type ReplicaVerify struct{ ReplicaPoint }

func (c *ReplicaVerify) Run() error {
	s, release, err := c.open(0)
	if err != nil {
		return err
	}
	defer release()
	p, err := s.Verify(context.Background(), c.Dataset, c.ID)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(p)
}

type ReplicaPin struct {
	ReplicaPoint
	Release bool `help:"Release this pin"`
}

func (c *ReplicaPin) Run() error {
	s, release, err := c.open(0)
	if err != nil {
		return err
	}
	defer release()
	return s.Pin(context.Background(), c.Dataset, c.ID, !c.Release)
}

type ReplicaPrune struct {
	ReplicaRoot
	MinimumDays int `default:"7" help:"Retention floor in days"`
}

func (c *ReplicaPrune) Run() error {
	s, release, err := c.open(c.MinimumDays)
	if err != nil {
		return err
	}
	defer release()
	return s.Prune(context.Background())
}
