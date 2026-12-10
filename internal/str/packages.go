// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	samtool "github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const manifestFileName = "manifest.yaml"

const packageLevelFailureKey = "_setup"

const (
	packageStagingDir = ".staging"

	packageLoadAttempts   = 3
	packageLoadRetryDelay = 30 * time.Second

	failZipManifest   = "reading the manifest from the zip failed"
	failZipExtract    = "zip extraction failed"
	failSetup         = "setup failed"
	failNoExecutables = "no executable candidates found"
	failNoPyEntry     = "no .py entry point candidates found"
	failReadDir       = "reading package dir"
	failSchema        = "tried --schema on"
	failManifestTool  = "tool "
)

var packageFailureStages = []struct{ prefix, stage string }{
	{failZipManifest, "zip_manifest"},
	{failZipExtract, "zip_extract"},
	{failSetup, "setup"},
	{failNoExecutables, "no_candidates"},
	{failNoPyEntry, "no_candidates"},
	{failReadDir, "read_dir"},
	{failSchema, "schema"},
	{failManifestTool, "manifest_executable"},
}

func failureMessage(stagePrefix string, cause error) string {
	return stagePrefix + ": " + cause.Error()
}

func packageFailureStage(msg string) string {
	for _, s := range packageFailureStages {
		if strings.HasPrefix(msg, s.prefix) {
			return s.stage
		}
	}
	return "other"
}

var errNotListedUpload = errors.New("the zip on disk is not the upload the platform lists")

type bundleVersion struct {
	contentHash  string
	uploadNumber int
}

type packageLoad struct {
	archive   string
	version   bundleVersion
	attempts  int
	notBefore time.Time
	gaveUp    bool
	reason    string
}

type deferredFailureReport struct {
	pkgName  string
	tools    []processedTool
	failures map[string]string
}

type DiscoveryFailedFunc func(pkgName, binaryName, errMsg string)

type LoadFailedFunc func(name string, version bundleVersion, reason string)

type PackageProcessor struct {
	toolsDir          string
	logger            *slog.Logger
	cache             map[string]string
	toolCache         map[string][]processedTool
	onDiscoveryFailed DiscoveryFailedFunc
	onLoadFailed      LoadFailedFunc
	fetchPending      func(pkgName string) bool
	publishedFailures map[string]map[string]string
	loggedFailures    map[string]string
	runner            *SandboxRunner
	classes           classPolicy
	now               func() time.Time
	loads             map[string]packageLoad
	retryAt           time.Time
	deferReports      bool
	deferredReports   []deferredFailureReport
	listing           PackageListingFunc
	discoveryPartial  bool

	delegatedMu   sync.RWMutex
	delegatedPkgs map[string]struct{}
	loadedHashes  map[string]string
	partialPkgs   map[string]struct{}
	toolOwners    map[string]string
}

func NewPackageProcessor(toolsDir string, logger *slog.Logger) *PackageProcessor {
	return &PackageProcessor{
		toolsDir:          toolsDir,
		logger:            logger.With("logger_name", "package-processor"),
		cache:             make(map[string]string),
		toolCache:         make(map[string][]processedTool),
		publishedFailures: make(map[string]map[string]string),
		now:               time.Now,
		loads:             make(map[string]packageLoad),
		loadedHashes:      make(map[string]string),
		loggedFailures:    make(map[string]string),
		delegatedPkgs:     make(map[string]struct{}),
		partialPkgs:       make(map[string]struct{}),
		toolOwners:        make(map[string]string),
	}
}

func (p *PackageProcessor) SetDiscoveryFailedHook(fn DiscoveryFailedFunc) {
	p.onDiscoveryFailed = fn
}

func (p *PackageProcessor) SetLoadFailedHook(fn LoadFailedFunc) {
	p.onLoadFailed = fn
}

func (p *PackageProcessor) SetFetchPending(fn func(pkgName string) bool) {
	p.fetchPending = fn
}

func (p *PackageProcessor) listedVersion(pkgName string) bundleVersion {
	if p.listing == nil {
		return bundleVersion{}
	}
	uploadNumber, contentHash, _, enforced := p.listing(pkgName)
	if !enforced {
		return bundleVersion{}
	}
	return bundleVersion{contentHash: contentHash, uploadNumber: uploadNumber}
}

type PackageListingFunc func(pkgName string) (uploadNumber int, contentHash string, loadable, enforced bool)

func (p *PackageProcessor) SetListing(fn PackageListingFunc) {
	p.listing = fn
}

func (p *PackageProcessor) listedArchive(pkgName string) (contentHash string, loadable bool) {
	if p.listing == nil {
		return "", true
	}
	_, contentHash, loadable, enforced := p.listing(pkgName)
	if !enforced {
		return "", true
	}
	return contentHash, loadable
}

func (p *PackageProcessor) rememberToolOwners() {
	owners := make(map[string]string)
	for pkgName, tools := range p.toolCache {
		for _, t := range tools {
			owners[pkgName+PackageToolSep+t.name] = pkgName
		}
	}
	p.delegatedMu.Lock()
	defer p.delegatedMu.Unlock()
	p.toolOwners = owners
}

func (p *PackageProcessor) toolPackage(toolName string) (owner string, exact bool) {
	p.delegatedMu.RLock()
	defer p.delegatedMu.RUnlock()
	if exactOwner, ok := p.toolOwners[toolName]; ok {
		return exactOwner, true
	}
	for name := range p.loadedHashes {
		owner = longerOwner(owner, name, toolName)
	}
	for name := range p.delegatedPkgs {
		owner = longerOwner(owner, name, toolName)
	}
	return owner, false
}

func longerOwner(owner, pkgName, toolName string) string {
	if len(pkgName) > len(owner) && strings.HasPrefix(toolName, pkgName+PackageToolSep) {
		return pkgName
	}
	return owner
}

func (p *PackageProcessor) loadedArchiveHash(pkgName string) string {
	p.delegatedMu.RLock()
	defer p.delegatedMu.RUnlock()
	return p.loadedHashes[pkgName]
}

func (p *PackageProcessor) rememberLoadedArchive(pkgName, contentHash string) {
	p.delegatedMu.Lock()
	defer p.delegatedMu.Unlock()
	p.loadedHashes[pkgName] = contentHash
}

func (p *PackageProcessor) forgetLoadedArchive(pkgName string) {
	p.delegatedMu.Lock()
	defer p.delegatedMu.Unlock()
	delete(p.loadedHashes, pkgName)
}

func (p *PackageProcessor) SetRunner(r *SandboxRunner) {
	p.runner = r
}

func (p *PackageProcessor) SetClassPolicy(policy classPolicy) {
	p.classes = policy
}

func packageExecutionClass(pkgDir string) string {
	manifest, err := readPackageManifest(filepath.Join(pkgDir, manifestFileName))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(manifest.ExecutionClass)
}

func delegatedPackageTools(pkgDir, pkgName, class string) []processedTool {
	manifest, err := readPackageManifest(filepath.Join(pkgDir, manifestFileName))
	if err != nil {
		return nil
	}
	tools := make([]processedTool, 0, len(manifest.Tools))
	for toolName, def := range manifest.Tools {
		execName := toolName
		if def.Executable != "" {
			execName = filepath.Base(def.Executable)
		}
		tools = append(tools, processedTool{
			name: toolName, packageName: pkgName, executable: filepath.Join(pkgDir, execName), toolDir: pkgDir,
			description: def.Description, timeoutSeconds: def.TimeoutSeconds, sandboxProfile: def.SandboxProfile,
			parameters:     def.Parameters,
			configSchema:   def.ConfigSchema,
			executionClass: class,
			capabilities:   manifest.Capabilities,
		})
	}
	return tools
}

func (p *PackageProcessor) setDelegated(pkgName string, delegated bool) {
	p.delegatedMu.Lock()
	defer p.delegatedMu.Unlock()
	if delegated {
		p.delegatedPkgs[pkgName] = struct{}{}
		return
	}
	delete(p.delegatedPkgs, pkgName)
}

func (p *PackageProcessor) setPartial(pkgName string, partial bool) {
	p.delegatedMu.Lock()
	defer p.delegatedMu.Unlock()
	if partial {
		p.partialPkgs[pkgName] = struct{}{}
		return
	}
	delete(p.partialPkgs, pkgName)
}

func (p *PackageProcessor) loadedComplete(pkgName string) bool {
	p.delegatedMu.RLock()
	defer p.delegatedMu.RUnlock()
	if _, loaded := p.loadedHashes[pkgName]; !loaded {
		return false
	}
	_, partial := p.partialPkgs[pkgName]
	return !partial
}

func (p *PackageProcessor) servedElsewhere(pkgName string) bool {
	p.delegatedMu.RLock()
	defer p.delegatedMu.RUnlock()
	_, delegated := p.delegatedPkgs[pkgName]
	return delegated
}

func (p *PackageProcessor) RemovePackageDir(name string) error {
	if p == nil || name == "" {
		return nil
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return fmt.Errorf("RemovePackageDir: invalid name %q", name)
	}
	base := filepath.Clean(p.toolsDir)
	pkgDir := filepath.Clean(filepath.Join(base, name))
	if !strings.HasPrefix(pkgDir, base+string(filepath.Separator)) {
		return fmt.Errorf("RemovePackageDir: resolved path %q escapes %q", pkgDir, base)
	}
	if err := os.RemoveAll(pkgDir); err != nil {
		return fmt.Errorf("remove package dir %s: %w", pkgDir, err)
	}
	p.logger.Info("removed package directory", "pkg", name, "dir", pkgDir)
	return nil
}

type packageManifest struct {
	Version        int                       `yaml:"version"`
	Tools          map[string]packageToolDef `yaml:"tools"`
	ExecutionClass string                    `yaml:"execution_class,omitempty"`
	Capabilities   map[string]any            `yaml:"capabilities,omitempty"`
}

type ManifestParamDef struct {
	Name        string `yaml:"name"`
	Type        string `yaml:"type"`
	Required    bool   `yaml:"required,omitempty"`
	Secret      bool   `yaml:"secret,omitempty"`
	Description string `yaml:"description,omitempty"`
}

type packageToolDef struct {
	Runtime        string             `yaml:"runtime"`
	Module         string             `yaml:"module"`
	Function       string             `yaml:"function"`
	ClassName      string             `yaml:"class_name"`
	Description    string             `yaml:"description"`
	TimeoutSeconds int                `yaml:"timeout_seconds"`
	SandboxProfile string             `yaml:"sandbox_profile"`
	Executable     string             `yaml:"executable,omitempty"`
	Parameters     []ManifestParamDef `yaml:"parameters,omitempty"`
	ConfigSchema   []ManifestParamDef `yaml:"config_schema,omitempty"`
	Effect         string             `yaml:"effect,omitempty"`
}

const PackageToolSep = "__"

const extractedZipSuffix = ".extracted"

type processedTool struct {
	name            string
	packageName     string
	executable      string
	toolDir         string
	description     string
	timeoutSeconds  int
	sandboxProfile  string
	parameters      []ManifestParamDef
	configSchema    []ManifestParamDef
	executionClass  string
	capabilities    map[string]any
	rawParameters   map[string]any
	rawConfigSchema []map[string]any
	effect          string
	schemaEffect    string
}

type PackageResult struct {
	Name        string
	Tools       []processedTool
	Errors      []string
	HashChanged bool
}

func (p *PackageProcessor) ProcessAll(ctx context.Context) (bool, []PackageResult, error) {
	entries, err := os.ReadDir(p.toolsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil, nil
		}
		return false, nil, fmt.Errorf("reading tools dir: %w", err)
	}

	changed := false
	var allTools []processedTool
	var results []PackageResult
	activePackages := make(map[string]struct{})

	p.retryAt = time.Time{}
	var rescanNextTime []string
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			p.forgetHashes(rescanNextTime)
			return false, nil, fmt.Errorf("scanning packages: %w", err)
		}
		if !entry.IsDir() {
			continue
		}
		pkgDir := filepath.Join(p.toolsDir, entry.Name())

		if !isPackageDir(pkgDir) {
			continue
		}
		if _, loadable := p.listedArchive(entry.Name()); !loadable {
			continue
		}
		activePackages[entry.Name()] = struct{}{}

		cachedTools, haveCached := p.toolCache[entry.Name()]
		if p.waitingOnFetch(entry.Name()) {
			allTools = append(allTools, cachedTools...)
			results = append(results, PackageResult{Name: entry.Name(), Tools: cachedTools})
			continue
		}

		hash, err := packageHash(pkgDir)
		if err != nil {
			p.logger.Warn("failed to hash package", "pkg", entry.Name(), "error", err)
			continue
		}

		previousHash, hadHash := p.cache[entry.Name()]
		changedBefore := changed
		hashChanged := false
		if previousHash != hash {
			p.logger.Info("detected new/changed package", "pkg", entry.Name())
			changed = true
			hashChanged = true
			p.cache[entry.Name()] = hash
		}

		var tools []processedTool
		var pkgErrors []string
		p.recoverLoadedArchive(pkgDir, entry.Name())
		archive := packageArchiveIdentity(pkgDir, p.loadedArchiveHash(entry.Name()))
		listed := p.listedVersion(entry.Name())
		_, failedBefore := p.loads[entry.Name()]
		if p.waitingOnFailedLoad(entry.Name(), archive, listed) {
			allTools = append(allTools, cachedTools...)
			results = append(results, PackageResult{Name: entry.Name(), Tools: cachedTools, HashChanged: hashChanged})
			continue
		}
		if hashChanged || failedBefore || len(p.publishedFailures[entry.Name()]) > 0 || !haveCached {
			var loadErr error
			tools, pkgErrors, loadErr = p.processPackage(ctx, pkgDir, entry.Name())
			if errors.Is(loadErr, errNotListedUpload) {
				p.logger.Info("the zip on disk is not the upload the platform lists; waiting for the listed upload", "pkg", entry.Name())
				p.restoreHash(entry.Name(), previousHash, hadHash)
				changed = changedBefore
				allTools = append(allTools, cachedTools...)
				results = append(results, PackageResult{Name: entry.Name(), Tools: cachedTools})
				continue
			}
			if loadErr != nil {
				p.recordFailedLoad(entry.Name(), archive, listed, loadErr)
				allTools = append(allTools, cachedTools...)
				results = append(results, PackageResult{Name: entry.Name(), Tools: cachedTools, Errors: pkgErrors, HashChanged: hashChanged})
				continue
			}
			delete(p.loads, entry.Name())
			if len(pkgErrors) > 0 && len(p.publishedFailures[entry.Name()]) == 0 {
				p.emitDiscoveryFailures(entry.Name(), tools, map[string]string{"_package": pkgErrors[0]})
			}
			if !hashChanged && !haveCached {
				changed = true
			}
			p.toolCache[entry.Name()] = tools
			if postHash, err := packageHash(pkgDir); err == nil {
				p.cache[entry.Name()] = postHash
			}
			p.logPackageFailure(entry.Name(), tools, pkgErrors)
			rescanNextTime = append(rescanNextTime, entry.Name())
		} else {
			tools = cachedTools
		}
		allTools = append(allTools, tools...)
		results = append(results, PackageResult{Name: entry.Name(), Tools: tools, Errors: pkgErrors, HashChanged: hashChanged})
	}

	if removed := p.forgetRemovedPackages(activePackages); len(removed) > 0 {
		changed = true
		results = append(results, removed...)
	}

	p.rememberToolOwners()
	if !changed {
		return false, results, nil
	}

	if err := p.writeMergedManifest(allTools); err != nil {
		return false, results, fmt.Errorf("writing merged manifest: %w", err)
	}

	p.logger.Info("generated merged manifest", "packages", len(activePackages), "totalTools", len(allTools))
	return true, results, nil
}

func (p *PackageProcessor) forgetHashes(names []string) {
	for _, name := range names {
		delete(p.cache, name)
	}
}

func (p *PackageProcessor) restoreHash(name, previousHash string, hadHash bool) {
	if hadHash {
		p.cache[name] = previousHash
		return
	}
	delete(p.cache, name)
}

func (p *PackageProcessor) forgetRemovedPackages(active map[string]struct{}) []PackageResult {
	var removed []PackageResult
	for name := range p.cache {
		if _, stillThere := active[name]; stillThere {
			continue
		}
		p.logger.Info("package removed", "pkg", name)
		delete(p.cache, name)
		delete(p.toolCache, name)
		delete(p.publishedFailures, name)
		delete(p.loads, name)
		p.forgetLoadedArchive(name)
		p.setPartial(name, false)
		delete(p.loggedFailures, name)
		p.setDelegated(name, false)
		removed = append(removed, PackageResult{Name: name})
	}
	return removed
}

func (p *PackageProcessor) logPackageFailure(pkgName string, tools []processedTool, pkgErrors []string) {
	if len(pkgErrors) == 0 || len(tools) > 0 {
		delete(p.loggedFailures, pkgName)
		return
	}
	stage := packageFailureStage(pkgErrors[0])
	versionAndStage := p.cache[pkgName] + "/" + stage
	if p.loggedFailures[pkgName] == versionAndStage {
		p.logger.Debug("package still fails", "pkg", pkgName, "errorCount", len(pkgErrors), "failureStage", stage)
		return
	}
	p.loggedFailures[pkgName] = versionAndStage
	p.logger.Error("failed to process package", "pkg", pkgName, "errorCount", len(pkgErrors), "failureStage", stage)
}

func (p *PackageProcessor) processPackage(ctx context.Context, pkgDir, pkgName string) (tools []processedTool, errs []string, loadErr error) {
	zipClass, fromZip, err := freshZipClass(pkgDir)
	if err != nil {
		if !p.classes.isDefaultSTR() {
			return nil, []string{failureMessage(failZipManifest, err)}, nil
		}
		p.logger.Warn("could not read the execution class from the zip; extracting it", "pkg", pkgName, "error", err)
		fromZip = false
	}
	if fromZip && !p.classes.servesClass(zipClass) {
		if keepErr := keepManifestOnly(pkgDir, p.logger); keepErr != nil {
			return nil, []string{fmt.Sprintf("zip extraction failed: %s", keepErr)}, nil
		}
		return p.toolsOfLoadedPackage(ctx, pkgDir, pkgName)
	}
	_, freshZips, err := listFreshZips(pkgDir)
	if err != nil {
		return nil, []string{failureMessage(failZipExtract, err)}, nil
	}
	if len(freshZips) == 0 {
		return p.toolsOfLoadedPackage(ctx, pkgDir, pkgName)
	}
	return p.loadBesideRunningVersion(ctx, pkgDir, pkgName, freshZips)
}

func (p *PackageProcessor) toolsOfLoadedPackage(ctx context.Context, pkgDir, pkgName string) ([]processedTool, []string, error) {
	class := packageExecutionClass(pkgDir)
	if !p.classes.servesClass(class) {
		p.setDelegated(pkgName, true)
		delegated := delegatedPackageTools(pkgDir, pkgName, class)
		p.logger.Info("package left to the STR that serves its execution class", "pkg", pkgName, "class", class, "tools", len(delegated))
		return delegated, nil, nil
	}
	p.setDelegated(pkgName, false)

	tools, errs, setupErr := p.discoverPackageTools(ctx, pkgDir, pkgName)
	if setupErr != nil {
		return nil, errs, setupErr
	}
	p.setPartial(pkgName, p.discoveryPartial)
	for i := range tools {
		tools[i].executionClass = class
	}
	return tools, errs, nil
}

func (p *PackageProcessor) loadBesideRunningVersion(ctx context.Context, pkgDir, pkgName string, freshZips []string) ([]processedTool, []string, error) {
	staging := filepath.Join(p.toolsDir, packageStagingDir, pkgName)
	incoming := filepath.Join(staging, stagedNewDir)
	replaced := filepath.Join(staging, stagedOldDir)
	if err := os.RemoveAll(staging); err != nil {
		return nil, nil, fmt.Errorf("clearing the staging folder: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(staging); err != nil {
			p.logger.Warn("failed to remove package staging directory", "pkg", pkgName, "error", err)
		}
	}()
	if err := errors.Join(os.MkdirAll(incoming, 0o755), os.MkdirAll(replaced, 0o755)); err != nil {
		return nil, nil, fmt.Errorf("creating the staging folder: %w", err)
	}
	archiveHash, err := archiveDigest(pkgDir, freshZips)
	if err != nil {
		return nil, nil, fmt.Errorf("reading the uploaded zip: %w", err)
	}
	if listed, _ := p.listedArchive(pkgName); listed != "" && listed != archiveHash {
		return nil, nil, errNotListedUpload
	}
	for _, name := range freshZips {
		p.logger.Info("extracting zip beside the running version", "pkg", pkgName, "zip", name)
		if err := extractZipFile(filepath.Join(pkgDir, name), incoming); err != nil {
			return nil, nil, fmt.Errorf("zip extraction failed: %w", err)
		}
	}

	class := packageExecutionClass(incoming)
	servedHere := p.classes.servesClass(class)
	var tools []processedTool
	var errs []string
	partial := false
	if servedHere {
		p.deferReports = true
		tools, errs, _ = p.discoverPackageTools(ctx, incoming, pkgName)
		partial = p.discoveryPartial
		p.deferReports = false
		reports := p.deferredReports
		p.deferredReports = nil
		if len(tools) == 0 && len(errs) > 0 {
			return nil, errs, errors.New(errs[0])
		}
		defer func() {
			for _, r := range reports {
				p.emitDiscoveryFailures(r.pkgName, r.tools, r.failures)
			}
		}()
	}

	if err := replacePackageContents(pkgDir, incoming, replaced); err != nil {
		return nil, errs, fmt.Errorf("replacing the running version: %w", err)
	}
	for _, name := range freshZips {
		if err := os.Rename(filepath.Join(pkgDir, name), filepath.Join(pkgDir, name+extractedZipSuffix)); err != nil {
			p.logger.Warn("failed to rename extracted zip", "pkg", pkgName, "zip", name, "error", err)
		}
	}
	p.rememberLoadedArchive(pkgName, archiveHash)
	p.setPartial(pkgName, partial)
	if !servedHere {
		p.setDelegated(pkgName, true)
		delegated := delegatedPackageTools(pkgDir, pkgName, class)
		p.logger.Info("package left to the STR that serves its execution class", "pkg", pkgName, "class", class, "tools", len(delegated))
		return delegated, nil, nil
	}
	p.setDelegated(pkgName, false)
	for i := range tools {
		tools[i].executionClass = class
		tools[i].toolDir = pkgDir
		if rel, err := filepath.Rel(incoming, tools[i].executable); err == nil && filepath.IsLocal(rel) {
			tools[i].executable = filepath.Join(pkgDir, rel)
		}
	}
	return tools, errs, nil
}

func archiveDigest(pkgDir string, zips []string) (string, error) {
	h := sha256.New()
	for _, name := range zips {
		f, err := os.Open(filepath.Join(pkgDir, name))
		if err != nil {
			return "", err
		}
		_, err = io.Copy(h, f)
		_ = f.Close()
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (p *PackageProcessor) recoverLoadedArchive(pkgDir, pkgName string) {
	if p.loadedArchiveHash(pkgName) != "" || freshArchiveIdentity(pkgDir) != "" {
		return
	}
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		return
	}
	var kept []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".zip"+extractedZipSuffix) {
			kept = append(kept, e.Name())
		}
	}
	if len(kept) == 0 {
		return
	}
	digest, err := archiveDigest(pkgDir, kept)
	if err != nil {
		p.logger.Warn("could not hash the zip of an unpacked package; its announcements carry no hash", "pkg", pkgName, "error", err)
		return
	}
	p.rememberLoadedArchive(pkgName, digest)
}

func isPackageArchiveName(name string) bool {
	return strings.Contains(name, ".zip")
}

func replacePackageContents(pkgDir, incoming, replaced string) (err error) {
	s := &skillSwap{skillDir: pkgDir, incoming: incoming, replaced: replaced}
	defer func() {
		if err == nil {
			return
		}
		if undoErr := s.rollback(); undoErr != nil {
			err = fmt.Errorf("%w; undo: %w", err, undoErr)
		}
	}()
	existing, err := os.ReadDir(pkgDir)
	if err != nil {
		return err
	}
	for _, e := range existing {
		if isPackageArchiveName(e.Name()) {
			continue
		}
		if moveErr := s.moveAside(e.Name()); moveErr != nil {
			return moveErr
		}
	}
	entries, err := os.ReadDir(incoming)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if isPackageArchiveName(e.Name()) {
			continue
		}
		if placeErr := s.place(e.Name()); placeErr != nil {
			return placeErr
		}
	}
	return nil
}

func packageArchiveIdentity(pkgDir, loadedHash string) string {
	if fresh := freshArchiveIdentity(pkgDir); fresh != "" {
		return fresh
	}
	return "loaded:" + loadedHash
}

func freshArchiveIdentity(pkgDir string) string {
	_, freshZips, err := listFreshZips(pkgDir)
	if err != nil || len(freshZips) == 0 {
		return ""
	}
	var id strings.Builder
	for _, name := range freshZips {
		info, err := os.Stat(filepath.Join(pkgDir, name))
		if err != nil {
			continue
		}
		fmt.Fprintf(&id, "%s:%d:%d\n", name, info.Size(), info.ModTime().UnixNano())
	}
	return id.String()
}

func (p *PackageProcessor) waitingOnFetch(pkgName string) bool {
	return p.fetchPending != nil && p.fetchPending(pkgName)
}

func (p *PackageProcessor) waitingOnFailedLoad(pkgName, archive string, listed bundleVersion) bool {
	load, failedBefore := p.loads[pkgName]
	if !failedBefore {
		return false
	}
	if load.archive != archive || load.version != listed {
		delete(p.loads, pkgName)
		return false
	}
	if load.gaveUp {
		p.reportFailedLoad(pkgName, load)
		return true
	}
	if p.now().Before(load.notBefore) {
		p.retryNoLaterThan(load.notBefore)
		return true
	}
	return false
}

func (p *PackageProcessor) recordFailedLoad(pkgName, archive string, listed bundleVersion, loadErr error) {
	load := p.loads[pkgName]
	if load.archive != archive || load.version != listed {
		load = packageLoad{archive: archive, version: listed}
	}
	load.attempts++
	load.reason = loadErr.Error()
	if load.attempts >= packageLoadAttempts {
		load.gaveUp = true
		p.loads[pkgName] = load
		p.logger.Error("package could not be loaded after the last attempt; reporting it failed",
			"pkg", pkgName, "attempts", load.attempts, "errorLen", len(load.reason))
		p.reportFailedLoad(pkgName, load)
		return
	}
	load.notBefore = p.now().Add(packageLoadRetryDelay)
	p.loads[pkgName] = load
	p.retryNoLaterThan(load.notBefore)
	p.logger.Warn("package load failed; trying again", "pkg", pkgName, "attempt", load.attempts,
		"of", packageLoadAttempts, "retryIn", packageLoadRetryDelay, "errorLen", len(load.reason))
}

func (p *PackageProcessor) reportFailedLoad(pkgName string, load packageLoad) {
	if p.onLoadFailed != nil {
		p.onLoadFailed(pkgName, load.version, load.reason)
	}
}

func (p *PackageProcessor) retryNoLaterThan(at time.Time) {
	if p.retryAt.IsZero() || at.Before(p.retryAt) {
		p.retryAt = at
	}
}

func (p *PackageProcessor) RetryDue() (time.Duration, bool) {
	if p.retryAt.IsZero() {
		return 0, false
	}
	return max(p.retryAt.Sub(p.now()), 0), true
}

func (p *PackageProcessor) discoverPackageTools(ctx context.Context, pkgDir, pkgName string) ([]processedTool, []string, error) {
	p.discoveryPartial = false
	if isFlatPythonPackage(pkgDir) {
		tools, errs := p.processFlatPythonPackage(ctx, pkgDir, pkgName)
		return tools, errs, nil
	}

	if err := SetupToolDirWithOptions(ctx, p.runner, pkgDir, false, p.logger); err != nil {
		setupErr := fmt.Errorf("%s: %w", failSetup, err)
		return nil, []string{failureMessage(failSetup, err)}, setupErr
	}

	schemaTools, schemaErrors := p.discoverExecutables(pkgDir, pkgName)
	schemaByName := make(map[string]*processedTool, len(schemaTools))
	for i := range schemaTools {
		schemaByName[schemaTools[i].name] = &schemaTools[i]
	}

	manifest, manifestErr := readPackageManifest(filepath.Join(pkgDir, manifestFileName))
	if manifestErr != nil && !errors.Is(manifestErr, fs.ErrNotExist) {
		p.logger.Warn("package manifest could not be decoded; every tool of the package is treated as side_effecting",
			"pkg", pkgName, "errorClass", samtool.ClassifyCause(manifestErr), "errorLen", len(manifestErr.Error()))
		for i := range schemaTools {
			schemaTools[i].effect = remotetool.EffectSideEffecting
		}
	}
	if manifestErr != nil || len(manifest.Tools) == 0 {
		if len(schemaTools) == 0 {
			p.logger.Info("no manifest and --schema found nothing, no tools discovered", "pkg", pkgName)
		}
		if manifestErr == nil && len(manifest.Capabilities) > 0 {
			for i := range schemaTools {
				schemaTools[i].capabilities = manifest.Capabilities
			}
		}
		return schemaTools, schemaErrors, nil
	}

	manifestTools, manifestErrors, manifestFailures := p.processFromManifest(pkgDir, pkgName, manifest)
	p.discoveryPartial = len(manifestFailures) > 0
	manifestByName := make(map[string]*processedTool, len(manifestTools))
	for i := range manifestTools {
		manifestByName[manifestTools[i].name] = &manifestTools[i]
	}

	var merged []processedTool
	for i := range schemaTools {
		if mt, ok := manifestByName[schemaTools[i].name]; ok {
			comparePackageToolFields(schemaTools[i].name, &schemaTools[i], mt, p.logger)
			applyManifestRuntimeSettings(&schemaTools[i], mt)
		}
		merged = append(merged, schemaTools[i])
	}
	for _, mt := range manifestTools {
		if _, covered := schemaByName[mt.name]; !covered {
			p.logger.Info("tool not in --schema output, using manifest fallback", "tool", mt.name, "pkg", pkgName)
			merged = append(merged, mt)
		}
	}

	schemaErrors = append(manifestErrors, schemaErrors...)

	if len(manifestFailures) > 0 {
		p.emitDiscoveryFailures(pkgName, merged, manifestFailures)
	}

	if len(manifest.Capabilities) > 0 {
		for i := range merged {
			merged[i].capabilities = manifest.Capabilities
		}
	}

	return merged, schemaErrors, nil
}

func (p *PackageProcessor) processFromManifest(pkgDir, pkgName string, manifest *packageManifest) (tools []processedTool, errors []string, failures map[string]string) {
	for toolName, def := range manifest.Tools {
		execName := toolName
		if def.Executable != "" {
			execName = filepath.Base(def.Executable)
		}
		executable, err := resolveExecutable(pkgDir, execName)
		if err != nil {
			msg := fmt.Sprintf("%s%q: %v", failManifestTool, toolName, err)
			p.logger.Warn("could not resolve executable", "tool", toolName, "pkg", pkgName, "execName", execName, "error", err)
			errors = append(errors, msg)
			if failures == nil {
				failures = make(map[string]string)
			}
			failures[toolName] = msg
			continue
		}
		if compatErr := hostExecCompatError(executable); compatErr != nil {
			msg := fmt.Sprintf("%s%q: %v", failManifestTool, toolName, compatErr)
			p.logger.Warn("tool cannot run on this host", "tool", toolName, "pkg", pkgName, "execName", execName, "error", compatErr)
			errors = append(errors, msg)
			if failures == nil {
				failures = make(map[string]string)
			}
			failures[toolName] = msg
			continue
		}
		effect := def.Effect
		if effect != "" && !remotetool.ValidEffect(effect) {
			p.logger.Warn("tool effect disagreement: the package manifest effect is neither read_only nor side_effecting; the tool is treated as side_effecting",
				"tool", toolName, "pkg", pkgName, "valueLength", len(effect))
			effect = remotetool.EffectSideEffecting
		}
		tools = append(tools, processedTool{
			name: toolName, packageName: pkgName, executable: executable, toolDir: pkgDir,
			description: def.Description, timeoutSeconds: def.TimeoutSeconds, sandboxProfile: def.SandboxProfile,
			parameters:   def.Parameters,
			configSchema: def.ConfigSchema,
			effect:       effect,
		})
	}
	return tools, errors, failures
}

func applyManifestRuntimeSettings(schema, manifest *processedTool) {
	if manifest.sandboxProfile != "" {
		schema.sandboxProfile = manifest.sandboxProfile
	}
	if manifest.effect != "" {
		schema.effect = resolveEffect(manifest.effect, schema.schemaEffect)
	}
	if manifest.timeoutSeconds > 0 {
		schema.timeoutSeconds = manifest.timeoutSeconds
	}
	schema.executionClass = manifest.executionClass
}

func comparePackageToolFields(toolName string, schema, manifest *processedTool, logger *slog.Logger) {
	warnEffectConflict(logger, toolName, manifest.effect, schema.schemaEffect)
	if schema.description != manifest.description && manifest.description != "" && schema.description != "" {
		logger.Warn("tool field disagreement: description differs; --schema wins",
			"tool", toolName,
			"schemaValue", schema.description,
			"manifestValue", manifest.description,
		)
	}

	if len(schema.parameters) > 0 && len(manifest.parameters) > 0 {
		schemaParamNames := make(map[string]string, len(schema.parameters))
		for _, p := range schema.parameters {
			schemaParamNames[p.Name] = p.Type
		}
		manifestParamNames := make(map[string]string, len(manifest.parameters))
		for _, p := range manifest.parameters {
			manifestParamNames[p.Name] = p.Type
		}
		for name, schType := range schemaParamNames {
			if mType, ok := manifestParamNames[name]; ok && mType != schType {
				logger.Warn("tool field disagreement: parameter type differs; --schema wins",
					"tool", toolName,
					"param", name,
					"schemaType", schType,
					"manifestType", mType,
				)
			}
		}
		for name := range manifestParamNames {
			if _, ok := schemaParamNames[name]; !ok {
				logger.Warn("tool field disagreement: parameter present in manifest but absent from --schema; --schema wins",
					"tool", toolName,
					"param", name,
				)
			}
		}
		for name := range schemaParamNames {
			if _, ok := manifestParamNames[name]; !ok {
				logger.Warn("tool field disagreement: parameter present in --schema but absent from manifest; --schema wins",
					"tool", toolName,
					"param", name,
				)
			}
		}
	}

	if len(schema.configSchema) > 0 && len(manifest.configSchema) > 0 {
		schemaConfigKeys := make(map[string]struct{}, len(schema.configSchema))
		for _, c := range schema.configSchema {
			schemaConfigKeys[c.Name] = struct{}{}
		}
		for _, c := range manifest.configSchema {
			if _, ok := schemaConfigKeys[c.Name]; !ok {
				logger.Warn("tool field disagreement: config_schema key present in manifest but absent from --schema; --schema wins",
					"tool", toolName,
					"key", c.Name,
				)
			}
		}
	}
}

func (p *PackageProcessor) discoverExecutables(pkgDir, pkgName string) ([]processedTool, []string) {
	var candidates []string
	var errors []string

	scanPyDir := func(subdir string) {
		dir := filepath.Join(pkgDir, "python", subdir)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if e.IsDir() || isVenvInfraExecutable(e.Name()) {
				continue
			}
			path := filepath.Join(dir, e.Name())
			if isWindowsPythonScript(path) {
				continue
			}
			if isExecutableFile(path) {
				candidates = append(candidates, path)
			}
		}
	}
	scanPyDir("bin")
	if runtimeGOOS() == "windows" {
		scanPyDir("Scripts")
	}

	if entries, err := os.ReadDir(pkgDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			path := filepath.Join(pkgDir, e.Name())
			if isNativeBinary(path) {
				p.logger.Debug("found native binary candidate", "file", e.Name(), "pkg", pkgName)
				candidates = append(candidates, path)
			}
		}
	}

	if len(candidates) == 0 {
		p.logger.Warn("no executable candidates found", "pkg", pkgName, "dir", pkgDir)
		return nil, []string{failNoExecutables}
	}

	discoveryStart := time.Now()
	pyPath := PythonPathFor(pkgDir)
	var tools []processedTool
	pendingFailures := make(map[string]string)
	pyBinPrefix := filepath.Join(pkgDir, "python", "bin") + string(os.PathSeparator)
	pyScriptsPrefix := filepath.Join(pkgDir, "python", "Scripts") + string(os.PathSeparator)
	for _, exe := range candidates {
		var envPyPath string
		if strings.HasPrefix(exe, pyBinPrefix) || strings.HasPrefix(exe, pyScriptsPrefix) {
			envPyPath = pyPath
		}
		binaryName := filepath.Base(exe)
		if compatErr := hostExecCompatError(exe); compatErr != nil {
			p.logger.Warn("skipping --schema for host-incompatible binary", "exe", binaryName, "pkg", pkgName, "error", compatErr)
			pendingFailures[binaryName] = compatErr.Error()
			continue
		}
		p.logger.Debug("running --schema", "exe", binaryName, "pkg", pkgName)
		schemaStart := time.Now()
		discovered, err := probeSchema(p.runner, exe, pkgDir, envPyPath, nil, "--schema")
		if err != nil {
			err = explainDiscoveryError(exe, err)
			p.logger.Warn("--schema failed", "exe", binaryName, "pkg", pkgName, "elapsed", time.Since(schemaStart),
				"errorClass", samtool.ClassifyCause(err), "errorLen", len(err.Error()))
			pendingFailures[binaryName] = err.Error()
			continue
		}
		p.logger.Debug("--schema succeeded", "exe", binaryName, "pkg", pkgName, "elapsed", time.Since(schemaStart), "tools", len(discovered))
		for toolName, schema := range discovered {
			tools = append(tools, processedTool{
				name:            toolName,
				packageName:     pkgName,
				executable:      exe,
				toolDir:         pkgDir,
				description:     schema.Description,
				timeoutSeconds:  schema.TimeoutSeconds,
				parameters:      jsonSchemaToParamDefs(schema.Parameters),
				configSchema:    configSchemaToParamDefs(schema.ConfigSchema),
				rawParameters:   schema.Parameters,
				rawConfigSchema: schema.ConfigSchema,
				schemaEffect:    schema.Effect,
			})
			p.logger.Debug("auto-discovered tool", "tool", toolName, "pkg", pkgName)
		}
	}

	summary := []any{
		"pkg", pkgName,
		"tools", len(tools),
		"binaries", len(candidates),
		"failed", len(pendingFailures),
		"elapsed", time.Since(discoveryStart),
	}
	p.logger.Debug("schema discovery complete", summary...)

	p.emitDiscoveryFailures(pkgName, tools, pendingFailures)
	p.discoveryPartial = len(pendingFailures) > 0

	if len(tools) == 0 && len(candidates) > 0 {
		msg := fmt.Sprintf("%s %d executables but none responded", failSchema, len(candidates))
		if first := firstFailure(pendingFailures); first != "" {
			msg += ": " + first
		}
		errors = append(errors, msg)
	}
	return tools, errors
}

func firstFailure(failures map[string]string) string {
	if len(failures) == 0 {
		return ""
	}
	return failures[slices.Sorted(maps.Keys(failures))[0]]
}

func (p *PackageProcessor) emitDiscoveryFailures(pkgName string, tools []processedTool, pendingFailures map[string]string) {
	if p.deferReports {
		p.deferredReports = append(p.deferredReports, deferredFailureReport{pkgName: pkgName, tools: tools, failures: pendingFailures})
		return
	}
	successfulNames := make(map[string]struct{}, len(tools))
	for _, t := range tools {
		successfulNames[t.name] = struct{}{}
	}

	cached := p.publishedFailures[pkgName]
	var nextCached map[string]string

	for binaryName, errMsg := range pendingFailures {
		if _, shadowed := successfulNames[binaryName]; shadowed {
			continue
		}
		if cached != nil && cached[binaryName] == errMsg {
			if nextCached == nil {
				nextCached = make(map[string]string)
			}
			nextCached[binaryName] = errMsg
			continue
		}
		if p.onDiscoveryFailed != nil {
			p.onDiscoveryFailed(pkgName, binaryName, errMsg)
		}
		if nextCached == nil {
			nextCached = make(map[string]string)
		}
		nextCached[binaryName] = errMsg
	}

	if nextCached == nil {
		delete(p.publishedFailures, pkgName)
	} else {
		p.publishedFailures[pkgName] = nextCached
	}
}

func jsonSchemaToParamDefs(schema map[string]any) []ManifestParamDef {
	if schema == nil {
		return nil
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok || len(props) == 0 {
		return nil
	}
	required := make(map[string]struct{})
	if reqs, ok := schema["required"].([]any); ok {
		for _, r := range reqs {
			if s, ok := r.(string); ok {
				required[s] = struct{}{}
			}
		}
	}
	defs := make([]ManifestParamDef, 0, len(props))
	for name, raw := range props {
		d := ManifestParamDef{Name: name, Type: "string"}
		if propMap, ok := raw.(map[string]any); ok {
			if t, ok := propMap["type"].(string); ok && t != "" {
				d.Type = t
			}
			if desc, ok := propMap["description"].(string); ok {
				d.Description = desc
			}
		}
		if _, req := required[name]; req {
			d.Required = true
		}
		defs = append(defs, d)
	}
	return defs
}

func configSchemaToParamDefs(schema []map[string]any) []ManifestParamDef {
	if len(schema) == 0 {
		return nil
	}
	defs := make([]ManifestParamDef, 0, len(schema))
	for _, entry := range schema {
		d := ManifestParamDef{}
		if n, ok := entry["name"].(string); ok {
			d.Name = n
		}
		if t, ok := entry["type"].(string); ok {
			d.Type = t
		}
		if s, ok := entry["secret"].(bool); ok {
			d.Secret = s
		}
		if desc, ok := entry["description"].(string); ok {
			d.Description = desc
		}
		if d.Name == "" {
			continue
		}
		defs = append(defs, d)
	}
	return defs
}

func isFlatPythonToolFile(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".py") &&
		!strings.HasPrefix(name, "__") && !strings.HasPrefix(name, ".")
}

func isFlatPythonPackage(dir string) bool {
	if len(findWheels(dir)) > 0 {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if isFlatPythonToolFile(name) {
			return true
		}
	}
	return false
}

func (p *PackageProcessor) processFlatPythonPackage(ctx context.Context, pkgDir, pkgName string) ([]processedTool, []string) {
	p.logger.Info("detected flat Python package", "pkg", pkgName)

	var candidates []string
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		return nil, []string{failureMessage(failReadDir, err)}
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if isFlatPythonToolFile(name) {
			candidates = append(candidates, filepath.Join(pkgDir, name))
		}
	}

	if len(candidates) == 0 {
		return nil, []string{failNoPyEntry}
	}

	p.logger.Info("running --schema discovery for flat Python", "pkg", pkgName, "candidates", len(candidates))
	var tools []processedTool
	pendingFailures := make(map[string]string)
	for _, pyFile := range candidates {
		discovered, discErr := probeSchema(p.runner, pyFile, pkgDir, PythonPathFor(pkgDir), nil, "--schema")
		if discErr != nil {
			binaryName := filepath.Base(pyFile)
			discErr = explainDiscoveryError(pyFile, discErr)
			p.logger.Warn("--schema failed for .py file", "file", binaryName, "pkg", pkgName,
				"errorClass", samtool.ClassifyCause(discErr), "errorLen", len(discErr.Error()))
			pendingFailures[binaryName] = discErr.Error()
			continue
		}
		for toolName, schema := range discovered {
			tools = append(tools, processedTool{
				name:            toolName,
				packageName:     pkgName,
				executable:      pyFile,
				toolDir:         pkgDir,
				description:     schema.Description,
				timeoutSeconds:  schema.TimeoutSeconds,
				parameters:      jsonSchemaToParamDefs(schema.Parameters),
				configSchema:    configSchemaToParamDefs(schema.ConfigSchema),
				rawParameters:   schema.Parameters,
				rawConfigSchema: schema.ConfigSchema,
				schemaEffect:    schema.Effect,
			})
			p.logger.Info("auto-discovered flat Python tool", "tool", toolName, "pkg", pkgName)
		}
	}

	p.emitDiscoveryFailures(pkgName, tools, pendingFailures)
	p.discoveryPartial = len(pendingFailures) > 0

	if len(tools) == 0 && len(candidates) > 0 {
		return nil, []string{fmt.Sprintf("%s %d .py files but none responded", failSchema, len(candidates))}
	}
	precompilePython(ctx, p.runner, pkgDir, p.logger)
	return tools, nil
}

func (p *PackageProcessor) writeMergedManifest(packageTools []processedTool) error {
	tools := make(map[string]map[string]any)

	for _, t := range packageTools {
		relDir, err := filepath.Rel(p.toolsDir, t.toolDir)
		if err != nil {
			relDir = t.toolDir
		}
		entry := map[string]any{
			"executable": filepath.Base(t.executable),
			"tool_dir":   "./" + relDir,
		}
		if t.description != "" {
			entry["description"] = t.description
		}
		if t.timeoutSeconds > 0 {
			entry["timeout_seconds"] = t.timeoutSeconds
		}
		if t.sandboxProfile != "" && t.sandboxProfile != "default" {
			entry["sandbox_profile"] = t.sandboxProfile
		}
		if t.executionClass != "" {
			entry["execution_class"] = t.executionClass
		}
		if t.rawParameters != nil {
			entry["parameters"] = t.rawParameters
		}
		if len(t.rawConfigSchema) > 0 {
			entry["config_schema"] = t.rawConfigSchema
		}
		if len(t.capabilities) > 0 {
			entry["capabilities"] = t.capabilities
		}
		if t.effect != "" {
			entry["effect"] = t.effect
		}
		key := t.name
		if t.packageName != "" {
			key = t.packageName + PackageToolSep + t.name
		}
		tools[key] = entry
	}

	manifest := map[string]any{"version": 1, "tools": tools}
	data, err := yaml.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("marshaling manifest: %w", err)
	}

	outPath := filepath.Join(p.toolsDir, manifestFileName)
	tmpPath := outPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		return fmt.Errorf("writing %s: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("renaming %s: %w", tmpPath, err)
	}
	return nil
}

func isPackageDir(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, "package.zip")); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(dir, "package.zip.extracted")); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(dir, manifestFileName)); err == nil {
		data, err := readFileIn(dir, manifestFileName)
		if err != nil {
			return false
		}
		return strings.Contains(string(data), "runtime:")
	}
	return false
}

func readPackageManifest(path string) (*packageManifest, error) {
	data, err := readFileIn(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return nil, err
	}
	var m packageManifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	return &m, nil
}

func packageHash(dir string) (string, error) {
	h := sha256.New()
	for _, name := range []string{
		"package.zip", "package.zip.extracted", manifestFileName,
		filepath.Join(".venv", ".sam-installed"),
	} {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		_, _ = fmt.Fprintf(h, "%s:%d:%d\n", name, info.Size(), info.ModTime().UnixNano())
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
