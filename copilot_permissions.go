package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
)

func addCopilotAllowedDirectory(src []byte, location, directory string) ([]byte, error) {
	if location == "" || directory == "" {
		return nil, errors.New("location and directory are required")
	}

	config := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(src)) > 0 {
		if err := json.Unmarshal(src, &config); err != nil {
			return nil, err
		}
	}
	if config == nil {
		config = map[string]json.RawMessage{}
	}

	locations := map[string]json.RawMessage{}
	if raw := config["locations"]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &locations); err != nil {
			return nil, fmt.Errorf("locations: %w", err)
		}
	}
	if locations == nil {
		locations = map[string]json.RawMessage{}
	}

	entry := map[string]json.RawMessage{}
	if raw := locations[location]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &entry); err != nil {
			return nil, fmt.Errorf("location %q: %w", location, err)
		}
	}
	if entry == nil {
		entry = map[string]json.RawMessage{}
	}

	var directories []string
	if raw := entry["allowed_directories"]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &directories); err != nil {
			return nil, fmt.Errorf("allowed_directories: %w", err)
		}
	}
	for _, existing := range directories {
		if existing == directory {
			return json.MarshalIndent(config, "", "  ")
		}
	}
	directories = append(directories, directory)

	raw, err := json.Marshal(directories)
	if err != nil {
		return nil, err
	}
	entry["allowed_directories"] = raw
	raw, err = json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	locations[location] = raw
	config["locations"], err = json.Marshal(locations)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(config, "", "  ")
}

func containerDirectoryExists(container, directory string) (bool, error) {
	check := exec.Command("docker", "exec", "--user", "vscode", container, "test", "-d", directory)
	output, err := check.CombinedOutput()
	if err == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("checking %q in container: %w: %s", directory, err, bytes.TrimSpace(output))
}

func allowCopilotDirectory(container, workspace, directory string) error {
	exists, err := containerDirectoryExists(container, directory)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("vault mount %q is unavailable; rebuild the container to add it", directory)
	}

	read := exec.Command("docker", "exec", "--user", "vscode", container, "sh", "-c",
		`dir=${COPILOT_HOME:-$HOME/.copilot}; if [ -f "$dir/permissions-config.json" ]; then cat "$dir/permissions-config.json"; else printf '{}'; fi`)
	src, err := read.Output()
	if err != nil {
		return fmt.Errorf("reading Copilot permissions: %w", err)
	}
	config, err := addCopilotAllowedDirectory(src, workspace, directory)
	if err != nil {
		return fmt.Errorf("updating Copilot permissions: %w", err)
	}

	write := exec.Command("docker", "exec", "-i", "--user", "vscode", container, "sh", "-c",
		`dir=${COPILOT_HOME:-$HOME/.copilot}; umask 077; mkdir -p "$dir" && cat > "$dir/permissions-config.json.tmp" && mv "$dir/permissions-config.json.tmp" "$dir/permissions-config.json"`)
	write.Stdin = bytes.NewReader(config)
	if output, err := write.CombinedOutput(); err != nil {
		return fmt.Errorf("writing Copilot permissions: %w: %s", err, bytes.TrimSpace(output))
	}
	return nil
}
