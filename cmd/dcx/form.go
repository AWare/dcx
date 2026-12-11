package main

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/AWare/dcx/internal/ui"
	"github.com/charmbracelet/huh"
)

// askOptions shows the one-shot form: the action, the shell, and toggles for
// what to pass in, all on one screen.
func askOptions(o *options, p *project) error {
	// the config picks the container, so it comes first and the actions follow
	// its container's state
	config := ""
	for _, c := range p.configs {
		if c.path == p.config {
			config = c.label
		}
	}
	var configs []huh.Option[string]
	for _, c := range p.configs {
		configs = append(configs, huh.NewOption(c.label+" ("+c.state.describe()+")", c.label))
	}
	lastPortConfig := config
	portOptions := func() []huh.Option[string] {
		c := p.configByLabel(config)
		if c == nil {
			return nil
		}
		if config != lastPortConfig {
			o.ports = nil
			lastPortConfig = config
		}
		var opts []huh.Option[string]
		for _, port := range configuredPorts(c.path) {
			opts = append(opts, huh.NewOption(port, port))
		}
		return opts
	}
	actionOptions := func() []huh.Option[action] {
		if c := p.configByLabel(config); c != nil {
			p.use(c)
		}
		allowed := allowedActions(p)
		if !slices.Contains(allowed, o.action) {
			o.action = allowed[0]
		}
		var opts []huh.Option[action]
		for _, a := range allowed {
			opts = append(opts, huh.NewOption(actionLabel(a), a))
		}
		return opts
	}

	_, ghErr := exec.LookPath("gh")
	directoryLabel := "worktree"
	if p.composite {
		directoryLabel = "child directory"
	}
	toggles, on := ui.Toggles("Pass through",
		ui.Toggle{Key: "worktree", Label: directoryLabel, On: !o.root, Hide: p.worktree == ""},
		ui.Toggle{Key: "gh", Label: "gh", On: o.gh, Hide: ghErr != nil},
		ui.Toggle{Key: "OPENAI_API_KEY", Label: "OpenAI", On: o.forwardKey["OPENAI_API_KEY"], Hide: os.Getenv("OPENAI_API_KEY") == ""},
		ui.Toggle{Key: "UNSLOTH_API_KEY", Label: "Unsloth", On: o.forwardKey["UNSLOTH_API_KEY"], Hide: os.Getenv("UNSLOTH_API_KEY") == ""},
		ui.Toggle{Key: "vault", Label: "notes", On: o.vault, Hide: !dirExists(vaultPath())},
		ui.Toggle{Key: "caches", Label: "cache", On: o.caches},
		ui.Toggle{Key: "playwright", Label: "playwright", On: o.playwright},
		ui.Toggle{Key: "verbose", Label: "verbose", On: o.verbose},
	)

	var additionalPort string
	form := ui.Form(
		huh.NewGroup(
			huh.NewSelect[string]().Title("Config").Inline(true).Options(configs...).Value(&config),
		).WithHideFunc(func() bool { return len(p.configs) < 2 }),
		huh.NewGroup(
			huh.NewSelect[action]().Title("Action").Inline(true).
				Options(actionOptions()...).OptionsFunc(actionOptions, &config).Value(&o.action),
		),
		huh.NewGroup(
			huh.NewSelect[string]().Title("Shell").Inline(true).
				Options(huh.NewOptions("fish", "bash", "zsh", "copilot")...).Value(&o.shell),
		).WithHideFunc(func() bool { return !o.action.shells() }),
		huh.NewGroup(
			huh.NewMultiSelect[string]().Title("Start background port forwarding").
				Options(portOptions()...).OptionsFunc(portOptions, &config).Value(&o.ports),
		).WithHideFunc(func() bool { return !o.action.ups() || len(portOptions()) == 0 }),
		huh.NewGroup(
			huh.NewInput().Title("Additional port to forward (optional)").Placeholder("1234 or 1234:5678").Value(&additionalPort),
		).WithHideFunc(func() bool { return !o.action.ups() }),
		huh.NewGroup(toggles).WithHideFunc(func() bool { return o.action == actDown }),
	)
	if err := ui.Run(form); err != nil {
		return err
	}
	p.use(p.configByLabel(config))
	if additionalPort != "" && o.action.ups() {
		host, container, mapped := strings.Cut(additionalPort, ":")
		if !mapped {
			container = host
		}
		if !validPort(host) || !validPort(container) {
			return fmt.Errorf("invalid port %q (use a number or host:container)", additionalPort)
		}
		if !slices.Contains(o.ports, additionalPort) {
			o.ports = append(o.ports, additionalPort)
		}
	}

	o.gh, o.vault, o.caches, o.verbose = on("gh"), on("vault"), on("caches"), on("verbose")
	o.playwright = on("playwright")
	o.root = p.worktree != "" && !on("worktree")
	for _, k := range forwardedKeys {
		o.forwardKey[k] = on(k)
	}
	o.actionSet = true
	return nil
}
