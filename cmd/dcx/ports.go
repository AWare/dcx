package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

func configuredPorts(config string) []string {
	data, err := os.ReadFile(config)
	var values struct {
		ForwardPorts []any `json:"forwardPorts" yaml:"forwardPorts"`
	}
	if err == nil {
		err = json.Unmarshal(data, &values)
	} else {
		source := filepath.Join(filepath.Dir(filepath.Dir(config)), "devenv.yaml")
		data, err = os.ReadFile(source)
		if err == nil {
			err = yaml.Unmarshal(data, &values)
		}
	}
	if err != nil {
		return nil
	}
	var ports []string
	for _, value := range values.ForwardPorts {
		var port string
		switch v := value.(type) {
		case int:
			port = strconv.Itoa(v)
		case float64:
			if float64(int(v)) != v {
				continue
			}
			port = strconv.Itoa(int(v))
		case string:
			port = v
		}
		host, container, mapped := strings.Cut(port, ":")
		if !mapped {
			container = host
		}
		if validPort(host) && validPort(container) && !slices.Contains(ports, port) {
			ports = append(ports, port)
		}
	}
	slices.Sort(ports)
	return ports
}

func validPort(value string) bool {
	port, err := strconv.Atoi(value)
	return err == nil && port >= 1 && port <= 65535 && strconv.Itoa(port) == value
}
