package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Token mode pushes the working tree to a managed project over the BCE token
// endpoints: probe which blobs the server lacks, upload only those, then
// publish the full blob set atomically. With --once it exits afterwards
// (non-zero on failure), which is what CI runs; otherwise it keeps watching.

const (
	probeBatch       = 50000   // server cap of /blobs/missing and publish
	uploadJSONBudget = 6 << 20 // JSON-encoded batch budget (server cap is 8 MiB)
	uploadMaxFiles   = 500     // file cap per /batch-upload request
)

func flagSet(name string) bool {
	set := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}

func runTokenMode(cfg config) {
	if cfg.projectID == "" {
		log.Fatal("--project-id (or BCE_PROJECT_ID) is required with --token")
	}
	client := &http.Client{Timeout: 120 * time.Second}
	last := ""
	push := func() error {
		published, err := pushNow(client, cfg, last)
		if err == nil {
			last = published
		}
		return err
	}
	if err := push(); err != nil {
		if cfg.once {
			log.Fatalf("push: %v", err)
		}
		log.Printf("initial push: %v", err)
	}
	if cfg.once {
		return
	}
	watch(cfg, func() {
		if err := push(); err != nil {
			log.Printf("push: %v", err)
		}
	})
}

// blobName matches the server's content address: sha256(path + content).
func blobName(path, content string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(path))
	_, _ = h.Write([]byte(content))
	return hex.EncodeToString(h.Sum(nil))
}

type publishResponse struct {
	SnapshotID string   `json:"snapshot_id"`
	Code       string   `json:"code"`
	Missing    []string `json:"missing"`
}

// pushNow publishes the current tree unless its blob set equals the one
// published last (watch mode); it returns the fingerprint it published.
// Files are hashed one at a time and only missing blobs are read back from
// disk during upload, keeping peak memory bounded on large repositories.
func pushNow(client *http.Client, cfg config, last string) (string, error) {
	paths, err := scanPaths(cfg.root)
	if err != nil {
		return "", err
	}
	relByName := make(map[string]string, len(paths))
	names := make([]string, 0, len(paths))
	for _, rel := range paths {
		normPath, content, ok := readIndexFile(cfg.root, rel)
		if !ok {
			continue
		}
		name := blobName(normPath, content)
		if _, dup := relByName[name]; dup {
			continue
		}
		relByName[name] = rel
		names = append(names, name)
	}
	if len(names) == 0 {
		return "", errors.New("no indexable files found")
	}
	sort.Strings(names)
	if len(names) > probeBatch {
		return "", fmt.Errorf("%d files exceed the %d-file publish limit", len(names), probeBatch)
	}
	sum := sha256.Sum256([]byte(strings.Join(names, "\n")))
	fingerprint := hex.EncodeToString(sum[:])
	if !cfg.once && fingerprint == last {
		return last, nil
	}
	var probe struct {
		Missing []string `json:"missing"`
	}
	if _, err := tokenRequest(client, cfg, "/blobs/missing", map[string]any{"blob_names": names}, &probe); err != nil {
		return "", fmt.Errorf("probe: %w", err)
	}
	if err := upload(client, cfg, relByName, probe.Missing); err != nil {
		return "", err
	}
	uploaded := len(probe.Missing)
	commit := cfg.commit
	if commit == "" {
		commit = gitValue(cfg.root, "rev-parse", "HEAD")
	}
	publishPath := "/projects/" + url.PathEscape(cfg.projectID) + "/publish"
	body := map[string]any{"commit": commit, "blob_names": names}
	var result publishResponse
	status, err := tokenRequest(client, cfg, publishPath, body, &result)
	if status == http.StatusConflict && result.Code == "missing_blobs" {
		// Another process collected blobs between probe and publish, or the
		// probe answered from a stale view: upload what is missing, once.
		if err := upload(client, cfg, relByName, result.Missing); err != nil {
			return "", err
		}
		uploaded += len(result.Missing)
		result = publishResponse{}
		_, err = tokenRequest(client, cfg, publishPath, body, &result)
	}
	if err != nil {
		return "", fmt.Errorf("publish: %w", err)
	}
	log.Printf("published %d files (%d uploaded) as %s, commit %s", len(names), uploaded, result.SnapshotID, shortCommit(commit))
	return fingerprint, nil
}

func upload(client *http.Client, cfg config, relByName map[string]string, missing []string) error {
	batch, size := []fileInput{}, 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := sendUploadBatch(client, cfg, batch); err != nil {
			return err
		}
		batch, size = []fileInput{}, 0
		return nil
	}
	for _, name := range missing {
		rel, ok := relByName[name]
		if !ok {
			return fmt.Errorf("upload: server requested unknown blob %s", name)
		}
		normPath, content, ok := readIndexFile(cfg.root, rel)
		if !ok {
			return fmt.Errorf("upload: %s is no longer readable", rel)
		}
		if blobName(normPath, content) != name {
			return fmt.Errorf("upload: %s changed while pushing", rel)
		}
		item := fileInput{Path: normPath, Content: content}
		encoded, err := json.Marshal(item)
		if err != nil {
			return fmt.Errorf("upload: encode %s: %w", rel, err)
		}
		itemSize := len(encoded) + 1 // comma separator in JSON array
		if len(batch) > 0 && (len(batch) >= uploadMaxFiles || size+itemSize > uploadJSONBudget) {
			if err := flush(); err != nil {
				return err
			}
		}
		batch = append(batch, item)
		size += itemSize
	}
	return flush()
}

func sendUploadBatch(client *http.Client, cfg config, batch []fileInput) error {
	var out struct {
		Code string `json:"code"`
	}
	status, err := tokenRequest(client, cfg, "/batch-upload", map[string]any{"blobs": batch}, &out)
	if err != nil {
		if status == http.StatusRequestEntityTooLarge && len(batch) > 1 {
			mid := len(batch) / 2
			if err := sendUploadBatch(client, cfg, batch[:mid]); err != nil {
				return err
			}
			return sendUploadBatch(client, cfg, batch[mid:])
		}
		return fmt.Errorf("upload: %w", err)
	}
	return nil
}

// tokenRequest posts JSON with the bearer token. Error bodies are decoded
// into output too (for codes such as missing_blobs) and returned as an error.
// 2xx responses must decode as valid JSON so proxy/SPA HTML pages cannot be
// mistaken for success.
func tokenRequest(client *http.Client, cfg config, path string, input, output any) (int, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, cfg.server+path, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfg.token)
	res, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return res.StatusCode, err
	}
	if res.StatusCode >= 300 {
		if output != nil {
			_ = json.Unmarshal(body, output)
		}
		return res.StatusCode, fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(body)))
	}
	if output != nil {
		if err := json.Unmarshal(body, output); err != nil {
			return res.StatusCode, fmt.Errorf("invalid JSON response from %s: %w", path, err)
		}
	}
	return res.StatusCode, nil
}

func shortCommit(c string) string {
	if c == "" {
		return "-"
	}
	if r := []rune(c); len(r) > 7 {
		return string(r[:7])
	}
	return c
}
