package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

const compositeFile = ".devcontainer/dcx.yaml"

type compositeConfig struct {
	Name     string             `yaml:"name"`
	Projects []compositeProject `yaml:"projects"`
}

type compositeProject struct {
	Path    string   `yaml:"path"`
	Repo    string   `yaml:"repo"`
	Enabled *bool    `yaml:"enabled"`
	Sparse  []string `yaml:"sparse"`
}

func (p compositeProject) enabled() bool { return p.Enabled == nil || *p.Enabled }

func relativeProjectPath(path string) bool {
	return path != "" && path != "." && !filepath.IsAbs(path) &&
		filepath.Clean(path) == path && path != ".." &&
		!strings.HasPrefix(path, ".."+string(filepath.Separator)) &&
		!strings.HasPrefix(path, "-")
}

func loadComposite(root string) (*compositeConfig, error) {
	data, err := os.ReadFile(filepath.Join(root, compositeFile))
	if err != nil {
		return nil, err
	}
	var cfg compositeConfig
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", compositeFile, err)
	}
	if cfg.Name == "" || len(cfg.Projects) == 0 {
		return nil, fmt.Errorf("%s needs a name and projects", compositeFile)
	}
	var paths []string
	for _, p := range cfg.Projects {
		if !relativeProjectPath(p.Path) || strings.HasPrefix(p.Path, ".devcontainer") {
			return nil, fmt.Errorf("invalid project path %q: use a relative child directory", p.Path)
		}
		for _, other := range paths {
			if p.Path == other || strings.HasPrefix(p.Path, other+"/") || strings.HasPrefix(other, p.Path+"/") {
				return nil, fmt.Errorf("overlapping project paths %q and %q", other, p.Path)
			}
		}
		paths = append(paths, p.Path)
		for _, sparse := range p.Sparse {
			if !relativeProjectPath(sparse) {
				return nil, fmt.Errorf("%s: invalid sparse directory %q", p.Path, sparse)
			}
		}
	}
	return &cfg, nil
}

func findComposite(dir string) (string, string, error) {
	wd, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", "", err
	}
	for root := wd; ; root = filepath.Dir(root) {
		if fileExists(filepath.Join(root, compositeFile)) {
			cfg, err := loadComposite(root)
			if err != nil {
				return "", "", err
			}
			if wd == root {
				return root, "", nil
			}
			rel, _ := filepath.Rel(root, wd)
			for _, p := range cfg.Projects {
				if p.enabled() && (rel == p.Path || strings.HasPrefix(rel, p.Path+"/")) {
					return root, rel, nil
				}
			}
		}
		if filepath.Dir(root) == root {
			break
		}
	}
	return "", "", nil
}

func compositeCommand(dir, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, os.Stderr, os.Stderr
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GH_PROMPT_DISABLED=1")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", name, args[0], err)
	}
	return nil
}

func checkoutComposite(root string, p compositeProject) error {
	dest := filepath.Join(root, p.Path)
	if _, err := os.Lstat(dest); err == nil {
		resolved, err := filepath.EvalSymlinks(dest)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil || !relativeProjectPath(rel) {
			return fmt.Errorf("%s resolves outside the workspace", p.Path)
		}
		if !dirExists(dest) {
			return fmt.Errorf("%s is not a directory", p.Path)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if p.Repo == "" {
		return fmt.Errorf("%s is missing; set repo to clone it, or enabled: false to skip it", p.Path)
	}
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || (rel != "." && !relativeProjectPath(rel)) {
		return fmt.Errorf("%s resolves outside the workspace", p.Path)
	}
	// Clone beside the destination so a failed clone cannot become an existing checkout.
	temp, err := os.MkdirTemp(parent, ".dcx-clone-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	args := []string{"repo", "clone", p.Repo, temp}
	if len(p.Sparse) > 0 {
		args = append(args, "--", "--filter=blob:none", "--sparse")
	}
	if err := compositeCommand(root, "gh", args...); err != nil {
		return err
	}
	if len(p.Sparse) > 0 {
		args := append([]string{"sparse-checkout", "set", "--cone", "--", ".devcontainer"}, p.Sparse...)
		if err := compositeCommand(temp, "git", args...); err != nil {
			return err
		}
	}
	return os.Rename(temp, dest)
}

func mergeComposite(dst, src map[string]any, prefix string) error {
	for key, value := range src {
		old, exists := dst[key]
		field := prefix + key
		if !exists {
			dst[key] = value
			continue
		}
		switch value := value.(type) {
		case map[string]any:
			target, ok := old.(map[string]any)
			if ok {
				if err := mergeComposite(target, value, field+"."); err != nil {
					return err
				}
				continue
			}
		case []any:
			target, ok := old.([]any)
			if ok && key != "runArgs" {
				for _, item := range value {
					found := false
					for _, previous := range target {
						if entry, ok := item.(map[string]any); ok && entry["name"] != nil {
							if prior, ok := previous.(map[string]any); ok && prior["name"] == entry["name"] && !reflect.DeepEqual(prior, entry) {
								return fmt.Errorf("conflicting %s entry %v", field, entry["name"])
							}
						}
						if reflect.DeepEqual(previous, item) && !strings.HasSuffix(key, "Command") {
							found = true
						}
					}
					if !found {
						target = append(target, item)
					}
				}
				dst[key] = target
				continue
			}
		}
		if !reflect.DeepEqual(old, value) {
			return fmt.Errorf("conflicting %s", field)
		}
	}
	return nil
}

func childCompositeSource(root string, p compositeProject) (map[string]any, error) {
	path := filepath.Join(root, p.Path, ".devcontainer")
	if fileExists(filepath.Join(path, "devcontainer.json")) {
		return nil, errors.New("raw devcontainer overrides cannot be composed; use devenv.yaml")
	}
	data, err := os.ReadFile(filepath.Join(path, "devenv.yaml"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg map[string]any
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	delete(cfg, "name")
	for key, value := range cfg {
		switch key {
		case "modules", "forwardPorts", "remoteEnv", "containerEnv", "plugins", "features",
			"updateRemoteUserUID", "capAdd", "securityOpt", "runArgs":
		case "onCreateCommand", "postCreateCommand", "postStartCommand":
			commands, ok := value.([]any)
			if !ok {
				return nil, fmt.Errorf("%s must be a list", key)
			}
			for _, item := range commands {
				command, ok := item.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("%s entries must be commands", key)
				}
				wd, ok := command["workingDirectory"].(string)
				if !ok {
					return nil, fmt.Errorf("%s needs workingDirectory", key)
				}
				if !filepath.IsAbs(wd) && !strings.HasPrefix(wd, "~") && !strings.Contains(wd, "$") {
					joined := filepath.ToSlash(filepath.Join(p.Path, wd))
					command["workingDirectory"] = "'" + strings.ReplaceAll(joined, "'", "'\"'\"'") + "'"
				}
			}
		case "mounts":
			// Relative host sources have a different meaning at the group root.
			if strings.Contains(string(data), "${localWorkspaceFolder}") || strings.Contains(string(data), "${localWorkspaceFolderBasename}") {
				return nil, errors.New("workspace-relative mounts need a group-level configuration")
			}
		default:
			return nil, fmt.Errorf("unsupported devenv field %q", key)
		}
	}
	return cfg, nil
}

func composeWorkspace(root string, cfg *compositeConfig) ([]byte, error) {
	merged := map[string]any{"name": cfg.Name}
	for _, p := range cfg.Projects {
		if !p.enabled() {
			continue
		}
		if err := checkoutComposite(root, p); err != nil {
			return nil, fmt.Errorf("%s: %w", p.Path, err)
		}
		child, err := childCompositeSource(root, p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.Path, err)
		}
		if err := mergeComposite(merged, child, ""); err != nil {
			return nil, fmt.Errorf("%s: %w", p.Path, err)
		}
	}
	data, err := yaml.Marshal(merged)
	return append([]byte("# generated by dcx from dcx.yaml; do not edit\n"), data...), err
}

func (p *project) compose() error {
	cfg, err := loadComposite(p.workspace)
	if err != nil {
		return err
	}
	path := filepath.Join(p.workspace, ".devcontainer/devenv.yaml")
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(old) > 0 && !bytes.HasPrefix(old, []byte("# generated by dcx from dcx.yaml; do not edit\n")) {
		return errors.New("refusing to overwrite hand-written .devcontainer/devenv.yaml; move it before composing")
	}
	data, err := composeWorkspace(p.workspace, cfg)
	if err != nil {
		return err
	}
	p.overrides, err = readCompositeOverrides(p.workspace, cfg)
	if err != nil {
		return err
	}
	if bytes.Equal(old, data) {
		return nil
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	p.needsGen = true
	return nil
}

func readCompositeOverrides(root string, cfg *compositeConfig) (map[string]any, error) {
	merged := map[string]any{}
	for _, p := range cfg.Projects {
		if !p.enabled() {
			continue
		}
		path := filepath.Join(root, p.Path, ".devcontainer/escapehatch.json")
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var overrides map[string]any
		if err := json.Unmarshal(data, &overrides); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		for key, value := range overrides {
			switch key {
			case "remoteEnv", "containerEnv", "customizations":
				if _, ok := value.(map[string]any); !ok {
					return nil, fmt.Errorf("%s: %s must be an object", path, key)
				}
			default:
				return nil, fmt.Errorf("%s: unsupported composite override %q", path, key)
			}
		}
		if err := mergeComposite(merged, overrides, ""); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	return merged, nil
}

func overlayComposite(dst, src map[string]any) {
	for key, value := range src {
		child, childOK := value.(map[string]any)
		old, oldOK := dst[key].(map[string]any)
		if childOK && oldOK {
			overlayComposite(old, child)
		} else {
			dst[key] = value
		}
	}
}

func (p *project) applyCompositeOverrides() error {
	if len(p.overrides) == 0 {
		return nil
	}
	for _, variant := range []string{"shared", "user"} {
		path := filepath.Join(p.workspace, ".devcontainer", variant, "devcontainer.json")
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var cfg map[string]any
		if err := json.Unmarshal(data, &cfg); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		overlayComposite(cfg, p.overrides)
		data, err = json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
			return err
		}
	}
	return nil
}
