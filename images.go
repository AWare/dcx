package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/AWare/dcx/internal/ui"
)

const oldImageAfter = 30 * 24 * time.Hour

type localImage struct {
	ID      string
	Created string
}

type imageContainer struct {
	Name   string
	Image  string
	Config struct {
		Image string
	}
}

func imageInspect(ref string) (*localImage, error) {
	out, err := exec.Command("docker", "image", "inspect", ref).Output()
	if err != nil {
		return nil, err
	}
	var images []localImage
	if json.Unmarshal(out, &images) != nil || len(images) != 1 {
		return nil, fmt.Errorf("unexpected docker image inspect output for %s", ref)
	}
	return &images[0], nil
}

func imageAge(image *localImage, now time.Time) (int, bool) {
	created, err := time.Parse(time.RFC3339Nano, image.Created)
	if err != nil || created.After(now) || now.Sub(created) < oldImageAfter {
		return 0, false
	}
	return int(now.Sub(created) / (24 * time.Hour)), true
}

// warnOldImages checks local Docker metadata only, so entering a shell never
// needs a registry request. Images without a devcontainer tag or container
// cannot be identified as devcontainer images after they are removed.
func warnOldImages(u *ui.UI, config string, now time.Time) {
	ids, err := exec.Command("docker", "ps", "-a", "-q", "--filter", "label=devcontainer.local_folder").Output()
	if err != nil {
		return
	}
	containers := make([]imageContainer, 0)
	for _, id := range strings.Fields(string(ids)) {
		out, err := exec.Command("docker", "inspect", id).Output()
		if err != nil {
			continue
		}
		var found []imageContainer
		if json.Unmarshal(out, &found) == nil && len(found) == 1 {
			containers = append(containers, found[0])
		}
	}

	refs := make(map[string]bool)
	if data, err := os.ReadFile(config); err == nil {
		var project struct {
			Image string
		}
		if json.Unmarshal(data, &project) == nil && project.Image != "" {
			refs[project.Image] = true
		}
	}
	for _, c := range containers {
		refs[c.Config.Image] = true
	}
	list, err := exec.Command("docker", "image", "ls", "--format", "{{.Repository}}:{{.Tag}}").Output()
	if err == nil {
		for _, ref := range strings.Fields(string(list)) {
			if strings.HasPrefix(ref, "mcr.microsoft.com/devcontainers/") ||
				strings.HasPrefix(ref, "mcr.microsoft.com/vscode/devcontainers/") ||
				strings.HasPrefix(ref, "ghcr.io/devcontainers/") {
				refs[ref] = true
			}
		}
	}

	images := make(map[string]*localImage)
	for ref := range refs {
		if ref != "" {
			if image, err := imageInspect(ref); err == nil {
				images[ref] = image
			}
		}
	}
	used := make(map[string]bool)
	for _, c := range containers {
		used[c.Image] = true
		current := images[c.Config.Image]
		running := current
		if running == nil || running.ID != c.Image {
			running, _ = imageInspect(c.Image)
		}
		if current != nil && current.ID != c.Image && running != nil &&
			newerImage(current, running) {
			u.Warn(fmt.Sprintf("%s uses an older local image than %s; run dcx --rebuild in its project",
				strings.TrimPrefix(c.Name, "/"), c.Config.Image))
			continue
		}
		if running != nil {
			if days, old := imageAge(running, now); old {
				u.Warn(fmt.Sprintf("%s uses a %d-day-old image (%s); run dcx --rebuild in its project",
					strings.TrimPrefix(c.Name, "/"), days, c.Config.Image))
			}
		}
	}

	for ref, image := range images {
		if used[image.ID] {
			continue
		}
		if days, old := imageAge(image, now); old {
			u.Warn(fmt.Sprintf("cached devcontainer image %s is %d days old; remove it with docker image rm if unused", ref, days))
		}
	}
}

func newerImage(current, running *localImage) bool {
	taggedAt, err := time.Parse(time.RFC3339Nano, current.Created)
	if err != nil {
		return false
	}
	inUseAt, err := time.Parse(time.RFC3339Nano, running.Created)
	return err == nil && taggedAt.After(inUseAt)
}
