// Command lexicons checks, publishes and verifies the sh.rcy.habit.* lexicons.
//
//	go run ./cmd/lexicons check
//	ATP_APP_PASSWORD=xxxx-xxxx-xxxx-xxxx go run ./cmd/lexicons publish <handle>
//	go run ./cmd/lexicons resolve
//
// Publishing writes each schema as a com.atproto.lexicon.schema record (record
// key = NSID) in the given account's repo. For the network to find them, DNS
// must also have:  _lexicon.habit.rcy.sh  TXT  "did=<that account's DID>"
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/lexicon"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

const lexiconDir = "lexicons"

type schemaFile struct {
	ID   string
	Path string
	Data map[string]any
}

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		log.Fatal("usage: lexicons check | publish <handle> | resolve")
	}
	ctx := context.Background()

	files, err := loadFiles()
	if err != nil {
		log.Fatal(err)
	}

	switch os.Args[1] {
	case "check":
		check(files)
	case "publish":
		if len(os.Args) < 3 {
			log.Fatal("usage: lexicons publish <handle>")
		}
		check(files)
		publish(ctx, files, os.Args[2])
	case "resolve":
		resolve(ctx, files)
	default:
		log.Fatalf("unknown command %q", os.Args[1])
	}
}

func loadFiles() ([]schemaFile, error) {
	var out []schemaFile
	err := filepath.WalkDir(lexiconDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".json") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var data map[string]any
		if err := json.Unmarshal(b, &data); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		id, _ := data["id"].(string)
		if _, err := syntax.ParseNSID(id); err != nil {
			return fmt.Errorf("%s: bad id: %w", path, err)
		}
		out = append(out, schemaFile{ID: id, Path: path, Data: data})
		return nil
	})
	return out, err
}

// check parses every schema with indigo's lexicon parser (which understands
// permission-set) and enforces the same-namespace rule for permission sets.
func check(files []schemaFile) {
	cat := lexicon.NewBaseCatalog()
	if err := cat.LoadDirectory(lexiconDir); err != nil {
		log.Fatalf("lexicon check failed: %v", err)
	}
	for _, f := range files {
		group := f.ID[:strings.LastIndex(f.ID, ".")+1]
		main, _ := f.Data["defs"].(map[string]any)["main"].(map[string]any)
		if main["type"] == "permission-set" {
			perms, _ := main["permissions"].([]any)
			for _, p := range perms {
				cols, _ := p.(map[string]any)["collection"].([]any)
				for _, c := range cols {
					if s, _ := c.(string); !strings.HasPrefix(s, group) {
						log.Fatalf("%s: permission set may only grant %s* collections, not %s", f.ID, group, s)
					}
				}
			}
		}
		fmt.Printf("ok  %s\n", f.ID)
	}
}

func publish(ctx context.Context, files []schemaFile, handle string) {
	password := os.Getenv("ATP_APP_PASSWORD")
	if password == "" {
		log.Fatal("set ATP_APP_PASSWORD to an app password for the publishing account")
	}
	atid, err := syntax.ParseAtIdentifier(strings.TrimPrefix(handle, "@"))
	if err != nil {
		log.Fatal(err)
	}
	c, err := atclient.LoginWithPassword(ctx, identity.DefaultDirectory(), atid, password, "", nil)
	if err != nil {
		log.Fatalf("login: %v", err)
	}
	for _, f := range files {
		record := map[string]any{"$type": "com.atproto.lexicon.schema"}
		for k, v := range f.Data {
			record[k] = v
		}
		err := c.Post(ctx, "com.atproto.repo.putRecord", map[string]any{
			"repo":       c.AccountDID.String(),
			"collection": "com.atproto.lexicon.schema",
			"rkey":       f.ID,
			"record":     record,
		}, nil)
		if err != nil {
			log.Fatalf("publish %s: %v", f.ID, err)
		}
		fmt.Printf("published  at://%s/com.atproto.lexicon.schema/%s\n", c.AccountDID, f.ID)
	}
	fmt.Printf("\nDNS record needed (once):\n  _lexicon.habit.rcy.sh  TXT  \"did=%s\"\n", c.AccountDID)
}

// resolve fetches each schema from the network the way a PDS would
// (DNS TXT -> DID -> PDS -> record) and compares it to the local file.
func resolve(ctx context.Context, files []schemaFile) {
	failed := false
	for _, f := range files {
		remote, err := lexicon.ResolveLexiconData(ctx, identity.DefaultDirectory(), syntax.NSID(f.ID))
		if err != nil {
			fmt.Printf("FAIL  %s: %v\n", f.ID, err)
			failed = true
			continue
		}
		delete(remote, "$type")
		a, _ := json.Marshal(remote)
		b, _ := json.Marshal(f.Data)
		if string(a) != string(b) {
			fmt.Printf("STALE %s: published version differs from %s (run publish)\n", f.ID, f.Path)
			failed = true
			continue
		}
		fmt.Printf("ok    %s\n", f.ID)
	}
	if failed {
		os.Exit(1)
	}
}
