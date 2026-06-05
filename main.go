package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultEUAPIBase = "https://eapi.pcloud.com"
	defaultUSAPIBase = "https://api.pcloud.com"
	defaultRemoteDir = "/Shared"
)

type config struct {
	token          string
	apiBase        string
	remoteDir      string
	renameIfExists bool
	shortLink      bool
	linkOnly       bool
	uniqueDir      bool
	timeout        time.Duration
}

type client struct {
	baseURL string
	token   string
	http    *http.Client
}

type apiResponse struct {
	Result int    `json:"result"`
	Error  string `json:"error"`
}

type metadata struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	FileID   int64  `json:"fileid"`
	FolderID int64  `json:"folderid"`
	IsFolder bool   `json:"isfolder"`
}

type createFolderResponse struct {
	apiResponse
	Metadata metadata `json:"metadata"`
}

type uploadResponse struct {
	apiResponse
	FileIDs  []int64    `json:"fileids"`
	Metadata []metadata `json:"metadata"`
}

type publicLinkResponse struct {
	apiResponse
	Link      string `json:"link"`
	ShortLink string `json:"shortlink"`
	Code      string `json:"code"`
	LinkID    int64  `json:"linkid"`
}

type uploadResult struct {
	RemotePath string
	FileID     int64
	FolderID   int64
	IsFolder   bool
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	cfg, inputPath, err := parseConfig(args, stderr)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, cfg.timeout)
	defer cancel()

	pc := &client{
		baseURL: strings.TrimRight(cfg.apiBase, "/"),
		token:   cfg.token,
		http: &http.Client{
			Timeout: cfg.timeout,
		},
	}

	info, err := os.Stat(inputPath)
	if err != nil {
		return err
	}

	var uploaded uploadResult
	if info.IsDir() {
		uploaded, err = uploadDirectory(ctx, pc, inputPath, cfg, stderr)
	} else {
		uploaded, err = uploadOneFile(ctx, pc, inputPath, cfg.remoteDir, cfg, stderr)
	}
	if err != nil {
		return err
	}

	link, err := pc.createPublicLink(ctx, uploaded, cfg.shortLink)
	if err != nil {
		return err
	}

	if cfg.linkOnly {
		fmt.Fprintln(stdout, link)
		return nil
	}

	fmt.Fprintf(stdout, "Uploaded: %s\n", uploaded.RemotePath)
	fmt.Fprintf(stdout, "Public link: %s\n", link)
	return nil
}

func parseConfig(args []string, output io.Writer) (config, string, error) {
	var cfg config
	var region string
	var apiBase string

	flags := flag.NewFlagSet("pcshare", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.StringVar(&cfg.token, "token", firstNonEmpty(os.Getenv("PCLOUD_TOKEN"), os.Getenv("PCLOUD_ACCESS_TOKEN")), "pCloud OAuth bearer token (or PCLOUD_TOKEN)")
	flags.StringVar(&region, "region", firstNonEmpty(os.Getenv("PCLOUD_REGION"), "eu"), "pCloud region: eu or us")
	flags.StringVar(&apiBase, "api", os.Getenv("PCLOUD_API_BASE"), "override API base URL")
	flags.StringVar(&cfg.remoteDir, "remote", defaultRemoteDir, "remote parent folder in pCloud")
	flags.BoolVar(&cfg.renameIfExists, "rename-if-exists", true, "rename uploaded files instead of overwriting")
	flags.BoolVar(&cfg.shortLink, "short", true, "request pc.cd short links")
	flags.BoolVar(&cfg.linkOnly, "link-only", false, "print only the public link")
	flags.BoolVar(&cfg.uniqueDir, "unique-dir", true, "append a timestamp to uploaded directory names")
	flags.DurationVar(&cfg.timeout, "timeout", 30*time.Minute, "HTTP timeout")
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), "Usage: %s [options] <file-or-directory>\n\nOptions:\n", flags.Name())
		flags.PrintDefaults()
	}

	if err := flags.Parse(args); err != nil {
		return config{}, "", err
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return config{}, "", errors.New("provide exactly one file or directory")
	}
	if strings.TrimSpace(cfg.token) == "" {
		return config{}, "", errors.New("missing token: set PCLOUD_TOKEN or pass -token")
	}
	cfg.remoteDir = normalizePCloudPath(cfg.remoteDir)
	if apiBase != "" {
		cfg.apiBase = apiBase
	} else {
		switch strings.ToLower(region) {
		case "eu", "eapi", "europe":
			cfg.apiBase = defaultEUAPIBase
		case "us", "api", "usa":
			cfg.apiBase = defaultUSAPIBase
		default:
			return config{}, "", fmt.Errorf("unknown region %q; use eu or us", region)
		}
	}

	return cfg, flags.Arg(0), nil
}

func uploadDirectory(ctx context.Context, pc *client, localRoot string, cfg config, stderr io.Writer) (uploadResult, error) {
	baseName := filepath.Base(filepath.Clean(localRoot))
	remoteName := baseName
	if cfg.uniqueDir {
		remoteName = uniqueName(baseName, time.Now())
	}
	remoteRoot := joinPCloudPath(cfg.remoteDir, remoteName)

	root, err := pc.ensureFolder(ctx, remoteRoot)
	if err != nil {
		return uploadResult{}, err
	}

	err = filepath.WalkDir(localRoot, func(localPath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(localRoot, localPath)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}

		remoteRel := filepath.ToSlash(rel)
		if entry.IsDir() {
			_, err := pc.ensureFolder(ctx, joinPCloudPath(remoteRoot, remoteRel))
			return err
		}
		if entry.Type()&fs.ModeType != 0 {
			fmt.Fprintf(stderr, "Skipping non-regular file: %s\n", localPath)
			return nil
		}
		remoteParent := joinPCloudPath(remoteRoot, path.Dir(remoteRel))
		_, err = uploadOneFile(ctx, pc, localPath, remoteParent, cfg, stderr)
		return err
	})
	if err != nil {
		return uploadResult{}, err
	}

	return uploadResult{
		RemotePath: remoteRoot,
		FolderID:   root.FolderID,
		IsFolder:   true,
	}, nil
}

func uploadOneFile(ctx context.Context, pc *client, localPath, remoteParent string, cfg config, stderr io.Writer) (uploadResult, error) {
	folder, err := pc.ensureFolder(ctx, remoteParent)
	if err != nil {
		return uploadResult{}, err
	}
	meta, err := pc.uploadFile(ctx, folder.FolderID, localPath, cfg.renameIfExists)
	if err != nil {
		return uploadResult{}, err
	}
	if meta.Path != "" {
		fmt.Fprintf(stderr, "Uploaded %s -> %s\n", localPath, meta.Path)
	}
	return uploadResult{
		RemotePath: firstNonEmpty(meta.Path, joinPCloudPath(remoteParent, meta.Name)),
		FileID:     meta.FileID,
		IsFolder:   false,
	}, nil
}

func (c *client) ensureFolder(ctx context.Context, remotePath string) (metadata, error) {
	parts := splitPCloudPath(remotePath)
	var current metadata
	current.FolderID = 0
	current.Path = "/"
	current.IsFolder = true

	for _, part := range parts {
		values := url.Values{}
		values.Set("folderid", strconv.FormatInt(current.FolderID, 10))
		values.Set("name", part)

		var response createFolderResponse
		if err := c.getJSON(ctx, "/createfolderifnotexists", values, &response); err != nil {
			return metadata{}, err
		}
		if err := checkAPIResult(response.apiResponse); err != nil {
			return metadata{}, fmt.Errorf("create folder %q: %w", part, err)
		}
		current = response.Metadata
		if !current.IsFolder {
			return metadata{}, fmt.Errorf("%q exists but is not a folder", current.Path)
		}
	}

	return current, nil
}

func (c *client) uploadFile(ctx context.Context, folderID int64, localPath string, renameIfExists bool) (metadata, error) {
	info, err := os.Stat(localPath)
	if err != nil {
		return metadata{}, err
	}
	if !info.Mode().IsRegular() {
		return metadata{}, fmt.Errorf("%s is not a regular file", localPath)
	}

	file, err := os.Open(localPath)
	if err != nil {
		return metadata{}, err
	}
	defer file.Close()

	values := url.Values{}
	values.Set("folderid", strconv.FormatInt(folderID, 10))
	values.Set("filename", filepath.Base(localPath))
	values.Set("mtime", strconv.FormatInt(info.ModTime().Unix(), 10))
	values.Set("nopartial", "1")
	if renameIfExists {
		values.Set("renameifexists", "1")
	}

	endpoint := c.baseURL + "/uploadfile?" + values.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, file)
	if err != nil {
		return metadata{}, err
	}
	request.ContentLength = info.Size()
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "application/octet-stream")

	var response uploadResponse
	if err := c.doJSON(request, &response); err != nil {
		return metadata{}, fmt.Errorf("upload %s: %w", localPath, err)
	}
	if err := checkAPIResult(response.apiResponse); err != nil {
		return metadata{}, fmt.Errorf("upload %s: %w", localPath, err)
	}
	if len(response.Metadata) == 0 {
		return metadata{}, fmt.Errorf("upload %s: response did not include metadata", localPath)
	}
	return response.Metadata[0], nil
}

func (c *client) createPublicLink(ctx context.Context, uploaded uploadResult, short bool) (string, error) {
	values := url.Values{}
	method := "/getfilepublink"
	if uploaded.IsFolder {
		method = "/getfolderpublink"
		values.Set("folderid", strconv.FormatInt(uploaded.FolderID, 10))
	} else {
		values.Set("fileid", strconv.FormatInt(uploaded.FileID, 10))
	}
	if short {
		values.Set("shortlink", "1")
	}

	var response publicLinkResponse
	if err := c.getJSON(ctx, method, values, &response); err != nil {
		return "", err
	}
	if err := checkAPIResult(response.apiResponse); err != nil {
		return "", fmt.Errorf("create public link: %w", err)
	}

	link := firstNonEmpty(response.ShortLink, response.Link)
	if link == "" && response.Code != "" {
		link = "https://my.pcloud.com/#page=publink&code=" + response.Code
	}
	if link == "" {
		return "", errors.New("public link response did not include a link")
	}
	return link, nil
}

func (c *client) getJSON(ctx context.Context, method string, values url.Values, target any) error {
	endpoint := c.baseURL + method
	if len(values) > 0 {
		endpoint += "?" + values.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	return c.doJSON(request, target)
}

func (c *client) doJSON(request *http.Request, target any) error {
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return fmt.Errorf("%s %s returned HTTP %d: %s", request.Method, request.URL.Path, response.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.NewDecoder(response.Body).Decode(target); err != nil {
		return fmt.Errorf("decode %s response: %w", request.URL.Path, err)
	}
	return nil
}

func checkAPIResult(response apiResponse) error {
	if response.Result == 0 {
		return nil
	}
	if response.Error != "" {
		return fmt.Errorf("pCloud result %d: %s", response.Result, response.Error)
	}
	return fmt.Errorf("pCloud result %d", response.Result)
}

func uniqueName(base string, t time.Time) string {
	return fmt.Sprintf("%s-%s", base, t.Format("20060102-150405"))
}

func normalizePCloudPath(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || value == "." || value == "/" {
		return "/"
	}
	value = strings.ReplaceAll(filepath.ToSlash(value), "\\", "/")
	value = path.Clean("/" + strings.TrimPrefix(value, "/"))
	if value == "." {
		return "/"
	}
	return value
}

func joinPCloudPath(parts ...string) string {
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.Trim(filepath.ToSlash(part), "/")
		if part != "" && part != "." {
			cleaned = append(cleaned, part)
		}
	}
	if len(cleaned) == 0 {
		return "/"
	}
	return "/" + path.Join(cleaned...)
}

func splitPCloudPath(value string) []string {
	value = normalizePCloudPath(value)
	if value == "/" {
		return nil
	}
	return strings.Split(strings.TrimPrefix(value, "/"), "/")
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
