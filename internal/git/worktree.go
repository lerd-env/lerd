package git

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
)

// Worktree represents a git worktree checkout for a registered site.
type Worktree struct {
	Name      string // subdirectory name under .git/worktrees/
	Branch    string // the branch's subdomain-safe key, unique within the site
	GitBranch string // the branch as git names it, slashes and full length kept
	Path      string // absolute path to checkout dir
	Label     string // Branch, or a free label when something else serves on that one
	Domain    string // "<label>.<siteDomain>"
}

// MainBranch returns the current branch of the main repo checkout at sitePath,
// or an empty string if it cannot be determined.
func MainBranch(sitePath string) string {
	data, err := os.ReadFile(filepath.Join(sitePath, ".git", "HEAD"))
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(data))
	const prefix = "ref: refs/heads/"
	if strings.HasPrefix(line, prefix) {
		return strings.TrimPrefix(line, prefix)
	}
	if len(line) >= 7 {
		return "detached-" + line[:7]
	}
	return ""
}

// IsMainRepo returns true if sitePath/.git is a directory (not a file).
// A file means the repo itself is a worktree, not the main checkout.
func IsMainRepo(sitePath string) bool {
	info, err := os.Stat(filepath.Join(sitePath, ".git"))
	if err != nil {
		return false
	}
	return info.IsDir()
}

// DetectWorktrees returns the list of active worktrees for the given site, each
// on an address nothing else of the site serves.
func DetectWorktrees(sitePath, siteDomain string) ([]Worktree, error) {
	wts, err := readWorktrees(sitePath)
	if len(wts) == 0 {
		return nil, err
	}
	reserved, used := reservedLabels(sitePath), map[string]bool{}
	for _, wt := range wts {
		used[wt.Branch] = true
	}
	for i := range wts {
		wts[i].Label = wts[i].Branch
		if reserved[wts[i].Branch] {
			wts[i].Label = freeLabel(wts[i].Branch, func(l string) bool { return reserved[l] || used[l] })
			used[wts[i].Label] = true
		}
		wts[i].Domain = wts[i].Label + "." + siteDomain
	}
	return wts, nil
}

// WorktreePaths lists the site's worktree checkouts without resolving their
// addresses, for config to read while it is still resolving the instances.
func WorktreePaths(sitePath string) []string {
	wts, _ := listWorktrees(sitePath)
	paths := make([]string, len(wts))
	for i, wt := range wts {
		paths[i] = wt.Path
	}
	return paths
}

// freeLabel is the first of branch-wt, branch-wt2, ... that is not taken.
func freeLabel(branch string, taken func(string) bool) string {
	label := branch + "-wt"
	for n := 2; taken(label); n++ {
		label = fmt.Sprintf("%s-wt%d", branch, n)
	}
	return label
}

// reservedLabels are the subdomains of the site at sitePath that a group
// secondary, a worker or an instance serves, which a worktree yields to.
func reservedLabels(sitePath string) map[string]bool {
	labels := map[string]bool{}
	site, err := config.FindSiteByPath(sitePath)
	if err != nil {
		return labels
	}
	for _, h := range append(config.WorkerSubdomainHosts(*site), site.DeclaredInstanceDomains()...) {
		if label, ok := strings.CutSuffix(h, "."+site.PrimaryDomain()); ok {
			labels[label] = true
		}
	}
	// By name too: an instance on a domain of its own still names its database
	// and its public address for the label.
	for _, name := range config.DeclaredInstanceNames(sitePath) {
		labels[name] = true
	}
	reg, err := config.LoadSites()
	if err != nil {
		return labels
	}
	for _, s := range reg.Sites {
		// By group too: a rename of the main reaches its secondaries after it.
		if s.IsGroupSecondary() && (site.IsGroupMain() && s.Group == site.Group || s.PrimaryDomain() == s.GroupSubdomain+"."+site.PrimaryDomain()) {
			labels[s.GroupSubdomain] = true
		}
	}
	return labels
}

// readWorktrees lists the site's checkouts with their keys, Domain unset.
func readWorktrees(sitePath string) ([]Worktree, error) {
	wts, err := listWorktrees(sitePath)
	assignKeys(filepath.Join(sitePath, ".git", "worktrees"), wts)
	return wts, err
}

// listWorktrees reads the checkouts git records for the site, Branch unset.
func listWorktrees(sitePath string) ([]Worktree, error) {
	if !IsMainRepo(sitePath) {
		return nil, nil
	}

	worktreesDir := filepath.Join(sitePath, ".git", "worktrees")
	entries, err := os.ReadDir(worktreesDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var result []Worktree
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		wtDir := filepath.Join(worktreesDir, name)

		branch := readBranch(wtDir)
		path := readCheckoutPath(wtDir)
		if path == "" {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			continue // checkout dir gone
		}

		result = append(result, Worktree{
			Name:      name,
			GitBranch: branch,
			Path:      path,
		})
	}
	return result, nil
}

// readBranch reads the branch name from .git/worktrees/<name>/HEAD.
func readBranch(wtDir string) string {
	data, err := os.ReadFile(filepath.Join(wtDir, "HEAD"))
	if err != nil {
		return "detached"
	}
	line := strings.TrimSpace(string(data))
	const prefix = "ref: refs/heads/"
	if strings.HasPrefix(line, prefix) {
		return strings.TrimPrefix(line, prefix)
	}
	// detached HEAD — use first 7 chars of SHA
	if len(line) >= 7 {
		return "detached-" + line[:7]
	}
	return "detached"
}

// readCheckoutPath reads the checkout directory path from .git/worktrees/<name>/gitdir.
func readCheckoutPath(wtDir string) string {
	data, err := os.ReadFile(filepath.Join(wtDir, "gitdir"))
	if err != nil {
		return ""
	}
	// gitdir contains the path to the .git file inside the checkout, e.g. /path/to/checkout/.git
	gitFile := strings.TrimSpace(string(data))
	return filepath.Dir(gitFile)
}

// EnsureWorktreeDeps sets up a worktree checkout with the dependencies it needs:
//   - vendor/ and node_modules/ are seeded from the main repo via a reflink
//     copy (near-instant on btrfs, xfs-reflink, APFS; plain copy on ext4),
//     then reconciled against the worktree's own lockfiles via
//     composer install / npm ci.
//   - paths listed in the main repo's .lerd.yaml worktree_include are copied
//     across, for gitignored files the app needs to run
//   - .env is copied from the main repo with APP_URL rewritten to http(s)://<worktreeDomain>
//
// Copying (rather than symlinking) is required because PHP resolves __DIR__
// through symlinks, which would make Composer's ClassLoader initialise
// against the main repo directory and silently load stale classes from
// there.
//
// out receives composer/npm install output; pass nil for the default
// stdout/stderr (which is what the watcher daemon's launchd unit captures
// to lerd-watcher.log).
func EnsureWorktreeDeps(mainRepoPath, worktreePath, worktreeDomain string, secured bool, out io.Writer) {
	ensureWorktreeDeps(mainRepoPath, worktreePath, worktreeDomain, secured, out, true)
}

func ensureWorktreeDeps(mainRepoPath, worktreePath, worktreeDomain string, secured bool, out io.Writer, inPass bool) {
	// Each entry: filesystem dir to seed from main, plus a sibling lockfile
	// (or files) that gates the copy. When the worktree's lockfile differs
	// from main's, skip the copy and let composer/npm rebuild the tree from
	// scratch — copying main's vendor/node_modules with a different package
	// set leaves stale autoload paths and bootstrap caches that fail to load
	// classes the worktree's lock doesn't include.
	//
	// public/build (Laravel's Vite manifest output) is intentionally NOT
	// seeded: it's a build artefact of the source tree, not a dependency
	// cache, and copying it makes the worktree silently render main's UI
	// even when the branch has touched assets. Fresh worktrees get
	// ViteManifestNotFoundException until `npm run dev` / `npm run build`
	// runs inside them, which is the honest signal.
	type seed struct {
		dir       string
		lockfiles []string // any one matching is enough; empty = always copy
	}
	seeds := []seed{
		{dir: "vendor", lockfiles: []string{"composer.lock"}},
		{dir: "node_modules", lockfiles: []string{
			"pnpm-lock.yaml", "yarn.lock", "bun.lockb", "bun.lock",
			"package-lock.json", "npm-shrinkwrap.json",
		}},
	}
	for _, s := range seeds {
		dst := filepath.Join(worktreePath, s.dir)
		if info, err := os.Lstat(dst); err == nil {
			if info.Mode()&os.ModeSymlink == 0 {
				continue // real dir already exists, leave it
			}
			_ = os.Remove(dst) // legacy symlink from older lerd, replace it
		}
		src := filepath.Join(mainRepoPath, s.dir)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if !lockfilesMatch(mainRepoPath, worktreePath, s.lockfiles) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			_, _ = os.Stderr.WriteString("[WARN] mkdir for " + s.dir + " into worktree: " + err.Error() + "\n")
			continue
		}
		if err := CopyTree(src, dst); err != nil {
			_, _ = os.Stderr.WriteString("[WARN] copy " + s.dir + " into worktree: " + err.Error() + "\n")
		}
	}

	copyWorktreeIncludes(mainRepoPath, worktreePath)

	// .env must be in place BEFORE InstallDependencies, since the JS build
	// step reads VITE_* env vars at compile time. Without this, the worktree
	// ships with assets compiled against missing env (Reverb host empty,
	// APP_URL falling back to literal "/", etc.).
	EnsureWorktreeEnv(mainRepoPath, worktreePath, worktreeDomain, secured)

	if err := installDependencies(worktreePath, out, inPass); err != nil {
		if out != nil {
			_, _ = io.WriteString(out, "[WARN] worktree dependency install: "+err.Error()+"\n")
		} else {
			_, _ = os.Stderr.WriteString("[WARN] worktree dependency install: " + err.Error() + "\n")
		}
	}
}

// copyWorktreeIncludes copies every path the main repo's .lerd.yaml lists in
// worktree_include into the worktree, when the worktree doesn't already have
// it. Gitignored files a project needs to run (local credentials, storage
// fixtures) are invisible to `git worktree add`, so the project names them
// there. A path that escapes the project root is skipped: .lerd.yaml is
// committed, and cloning a repo must never pull files from elsewhere on the
// machine into a checkout.
func copyWorktreeIncludes(mainRepoPath, worktreePath string) {
	cfg, _ := config.LoadProjectConfig(mainRepoPath)
	if cfg == nil {
		return
	}
	for _, entry := range cfg.WorktreeInclude {
		rel := strings.TrimSpace(entry)
		if rel == "" || !filepath.IsLocal(rel) {
			continue
		}
		src := filepath.Join(mainRepoPath, rel)
		info, err := os.Lstat(src)
		if err != nil {
			continue
		}
		dst := filepath.Join(worktreePath, rel)
		if _, err := os.Lstat(dst); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			_, _ = os.Stderr.WriteString("[WARN] mkdir for worktree_include " + rel + ": " + err.Error() + "\n")
			continue
		}
		if info.IsDir() {
			err = CopyTree(src, dst)
		} else {
			err = copyFileWithMode(src, dst, info.Mode().Perm())
		}
		if err != nil {
			_, _ = os.Stderr.WriteString("[WARN] copy worktree_include " + rel + ": " + err.Error() + "\n")
		}
	}
}

// lockfilesMatch returns true when the first lockfile that exists in main
// has byte-identical contents to the same file in the worktree. An empty
// list (no lockfile-gated dir) returns true so callers always copy.
// A lockfile that exists in main but is missing in the worktree counts as a
// mismatch — the package set differs, do not seed stale state.
func lockfilesMatch(mainRepoPath, worktreePath string, lockfiles []string) bool {
	if len(lockfiles) == 0 {
		return true
	}
	for _, name := range lockfiles {
		mainData, err := os.ReadFile(filepath.Join(mainRepoPath, name))
		if err != nil {
			continue
		}
		wtData, err := os.ReadFile(filepath.Join(worktreePath, name))
		if err != nil {
			return false
		}
		return bytes.Equal(mainData, wtData)
	}
	return true
}

// SyncWorktreeURL points a worktree's env at a new domain or scheme, then lays
// its env_overrides back on top, since the URL sync alone writes the bare
// domain over a URL the map declares.
func SyncWorktreeURL(mainRepoPath, worktreePath, domain string, secured bool) error {
	if err := config.SyncSiteURL(worktreePath, domain, secured); err != nil {
		return err
	}
	EnsureWorktreeEnv(mainRepoPath, worktreePath, domain, secured)
	return nil
}

// EnsureWorktreeEnv seeds the worktree's env file from the main repo when
// missing (gitignored, so `git worktree add` never carries it across) and
// rewrites the framework's url_key to the worktree domain. The env file, its
// format and url_key all come from the framework definition, so every framework
// is seeded where it actually reads: Symfony's .env.local / DEFAULT_URI,
// CodeIgniter's config/.env / app.baseURL, WordPress's wp-config.php / WP_HOME,
// Magento's app/etc/env.php (php-array, whose base URL lives in the database so
// it declares no url_key and only the file is carried across for its database
// credentials). When the main repo's .lerd.yaml defines env_overrides, those
// dotenv templates are resolved and layered on top — only keys declared in
// env_overrides are touched, so partial overrides (e.g. SESSION_DOMAIN only)
// don't suppress the url_key rewrite. Idempotent and cheap; safe to call on
// every request.
func EnsureWorktreeEnv(mainRepoPath, worktreePath, worktreeDomain string, secured bool) {
	scheme := "http"
	if secured {
		scheme = "https"
	}

	envFile, format, fw, ok := worktreeEnvTarget(mainRepoPath)
	if !ok {
		return
	}
	urlKey := "APP_URL"
	var worktreeURLKeys []string
	if fw != nil {
		if k := fw.Env.URLKey; k != "" {
			urlKey = k
		}
		worktreeURLKeys = fw.Env.WorktreeURLKeys
	}

	worktreeEnv := filepath.Join(worktreePath, envFile)
	if _, err := os.Lstat(worktreeEnv); err != nil {
		mainEnv := filepath.Join(mainRepoPath, envFile)
		if err := os.MkdirAll(filepath.Dir(worktreeEnv), 0o755); err != nil {
			return
		}
		if err := copyFile(mainEnv, worktreeEnv); err != nil {
			return
		}
	}

	updates := map[string]string{}
	// url_key: none opts out (Magento keeps its base URL in the database), so the
	// seeded file is left as copied and only its database credentials carry over.
	if !strings.EqualFold(urlKey, "none") {
		updates[urlKey] = config.SiteURL(worktreeDomain, secured)
	}
	// worktree_url_keys point the seeded file at the worktree's own domain even
	// when url_key is none, so a database-hosted base URL (Magento) is overridden
	// and the worktree serves itself instead of redirecting to the parent.
	for _, k := range worktreeURLKeys {
		updates[k] = config.SiteURL(worktreeDomain, secured) + "/"
	}

	// env_overrides are dotenv KEY=VALUE templates (Laravel multi-tenancy and
	// similar); they don't apply to the php-config formats.
	if format == envfile.FormatDotenv {
		if overrides := config.EnvOverrides(mainRepoPath, worktreeDomain, scheme, true); len(overrides) > 0 {
			// An isolated worktree's database key belongs to SetWorktreeDBIsolated,
			// and a template for it would clobber it on the next watcher tick.
			dbIsolated := config.WorktreeDBIsolated(worktreePath)
			binding := config.DBEnvBindingFor(mainRepoPath)
			for k, v := range overrides {
				if dbIsolated && (k == "DB_DATABASE" || k == binding.NameKey || k == binding.URLKey) {
					continue
				}
				updates[k] = v
			}
		}
	}

	for k, v := range committedDefaultConnection(mainRepoPath, worktreePath, envFile, format) {
		if _, chosen := updates[k]; !chosen {
			updates[k] = v
		}
	}
	// The worktree's personal override file wins here as it does in lerd env.
	personal, _ := envfile.ReadOverride(worktreePath)
	for k := range personal {
		delete(updates, k)
	}

	if len(updates) == 0 {
		return
	}
	_ = envfile.ApplyUpdatesIn(worktreeEnv, format, updates)
}

// worktreeEnvTarget resolves the env file and format a worktree writes, through
// the framework definition the Env tab, doctor and env wiring use too. ok is
// false for a file outside the checkout.
func worktreeEnvTarget(mainRepoPath string) (envFile, format string, fw *config.Framework, ok bool) {
	envFile, format = ".env", "dotenv"
	if fwName, found := config.DetectFrameworkForDir(mainRepoPath); found {
		if f, found := config.GetFrameworkForDir(fwName, mainRepoPath); found {
			file, ff := f.Env.ResolveWrite(mainRepoPath)
			if !filepath.IsLocal(file) {
				return "", "", nil, false
			}
			envFile, format, fw = file, ff, f
		}
	}
	return envFile, format, fw, true
}

// ApplyWorktreeWorkerEnv writes a framework's worktree worker_env into the
// worktree's env file before a worker it names starts there, so the worker
// stops sharing the parent's queue. Keys the project's env_overrides set win.
func ApplyWorktreeWorkerEnv(mainRepoPath, worktreePath, worktreeDomain string, secured bool, env map[string]string) error {
	envFile, format, _, ok := worktreeEnvTarget(mainRepoPath)
	if !ok {
		return nil
	}
	if format != envfile.FormatDotenv {
		return fmt.Errorf("worktree worker_env needs a dotenv env file, %s is %s", envFile, format)
	}
	scheme := "http"
	if secured {
		scheme = "https"
	}
	tmpl := config.EnvTemplate(mainRepoPath, worktreeDomain, scheme)
	cfg, _ := config.LoadProjectConfig(mainRepoPath)
	updates := map[string]string{}
	for k, v := range env {
		if cfg != nil {
			if _, own := cfg.EnvOverrides[k]; own {
				continue
			}
		}
		resolved := tmpl.Replace(v)
		if p := config.UnknownPlaceholder(resolved); p != "" {
			return fmt.Errorf("worktree worker_env %s uses %s, a placeholder this lerd does not know; update lerd", k, p)
		}
		updates[k] = resolved
	}
	if len(updates) == 0 {
		return nil
	}
	return envfile.ApplyUpdatesIn(filepath.Join(worktreePath, envFile), format, updates)
}

// committedDefaultConnection is the parent's connection for a worktree whose file
// is tracked and untouched, as Yii's config/db.php is: it holds the app's default,
// not a choice, and cannot reach the parent's database. A hand edit stays.
func committedDefaultConnection(mainRepoPath, worktreePath, envFile, format string) map[string]string {
	key, parent := config.DBURLFor(mainRepoPath)
	if key == "" || parent == "" {
		return nil
	}
	mine := envfile.Reader(filepath.Join(worktreePath, envFile), format)(key)
	if mine == "" || config.SameDBURLHost(mine, parent) {
		return nil
	}
	if exec.Command("git", "-C", worktreePath, "ls-files", "--error-unmatch", envFile).Run() != nil {
		return nil
	}
	if exec.Command("git", "-C", worktreePath, "diff", "--quiet", "HEAD", "--", envFile).Run() != nil {
		return nil
	}
	return config.DBURLConnection(mainRepoPath)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

var nonSlugChars = regexp.MustCompile(`[^a-z0-9-]`)
var multiHyphen = regexp.MustCompile(`-{2,}`)

// maxSlug leaves room in a 63-character DNS label for what lerd adds to a slug.
const maxSlug = 50

// SanitizeBranch converts a branch name to a subdomain-safe slug. Two branches
// can share one, so a worktree is looked up by its Branch, never by this.
func SanitizeBranch(branch string) string {
	s := slugify(branch)
	if len(s) > maxSlug {
		s = strings.TrimRight(s[:maxSlug], "-")
	}
	if s == "" {
		return "branch"
	}
	return s
}

// slugify is SanitizeBranch at full length.
func slugify(branch string) string {
	s := strings.ToLower(branch)
	// Replace common separators with hyphens
	s = strings.NewReplacer("/", "-", "_", "-", ".", "-").Replace(s)
	// Strip anything not alphanumeric or hyphen
	s = nonSlugChars.ReplaceAllString(s, "")
	// Collapse consecutive hyphens
	s = multiHyphen.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

// EnsureNewWorktreeDeps provisions a worktree just created, outside a reconcile
// pass. Its install neither reads nor writes the pass's failed-lockfile memo, so
// an install that failed for another worktree does not skip this one.
func EnsureNewWorktreeDeps(mainRepoPath, worktreePath, worktreeDomain string, secured bool, out io.Writer) {
	ensureWorktreeDeps(mainRepoPath, worktreePath, worktreeDomain, secured, out, false)
}
