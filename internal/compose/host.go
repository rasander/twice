package compose

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
)

// Keep host-wide discovery separate from the inspected instances that
// Twice can operate on. Never request arbitrary labels or command lines.
const infoFormat = `{"ServerVersion":{{json .ServerVersion}},"DockerRootDir":{{json .DockerRootDir}},"OperatingSystem":{{json .OperatingSystem}},"NCPU":{{.NCPU}},"MemTotal":{{.MemTotal}},"Images":{{.Images}}}`
const containerFormat = `{"ID":{{json .ID}},"Name":{{json .Names}},"Image":{{json .Image}},"State":{{json .State}},"Status":{{json .Status}},"Project":{{json (.Label "com.docker.compose.project")}},"Service":{{json (.Label "com.docker.compose.service")}},"OneOff":{{json (.Label "com.docker.compose.oneoff")}}}`

type Container struct {
	ID, Name, Image, State, Status string
	Project, Service, OneOff       string
}

func (c Container) Unhealthy() bool {
	return c.State == "running" && strings.Contains(c.Status, "(unhealthy)")
}

type HostSnapshot struct {
	ServerVersion, DockerRootDir, OperatingSystem string
	NCPU, Images                                  int
	MemTotal                                      uint64
	Disk                                          Disk
	Containers                                    []Container
	InventoryError                                bool
}

type Disk struct {
	Path             string
	Total, Available uint64
}

func (c Client) HostStatus(ctx context.Context) HostSnapshot {
	var host HostSnapshot
	data, err := c.invoke(ctx, "", nil, "Docker info", "info", "--format", infoFormat)
	if err != nil || json.Unmarshal(data, &host) != nil || host.ServerVersion == "" {
		return HostSnapshot{Disk: diskSpace("/")}
	}
	host.Disk = dockerDisk(host.DockerRootDir, host.OperatingSystem)
	host.Containers, err = c.containers(ctx)
	host.InventoryError = err != nil
	return host
}

// Private

func (c Client) containers(ctx context.Context) ([]Container, error) {
	raw, err := c.invoke(ctx, "", nil, "container list", "container", "ls", "--all", "--no-trunc", "--format", containerFormat)
	if err != nil {
		return nil, err
	}
	items, err := rows[Container](raw)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if !containerID.MatchString(item.ID) || item.Name == "" || item.State == "" {
			return nil, errors.New("invalid Docker container list")
		}
	}
	slices.SortFunc(items, func(a, b Container) int { return strings.Compare(a.Name, b.Name) })
	return items, nil
}

// Helpers

// Docker Desktop's data directory can be inside a VM. In that case
// report the local root filesystem with its own label.
func dockerDisk(root, system string) Disk {
	if runtime.GOOS == "linux" && !strings.Contains(system, "Docker Desktop") && filepath.IsAbs(root) {
		if disk := diskSpace(root); disk.Total > 0 {
			return disk
		}
	}
	return diskSpace("/")
}

func diskSpace(path string) Disk {
	var stats syscall.Statfs_t
	if syscall.Statfs(path, &stats) != nil || stats.Bsize <= 0 || stats.Bavail > stats.Blocks {
		return Disk{}
	}
	block := uint64(stats.Bsize)
	return Disk{Path: path, Total: stats.Blocks * block, Available: stats.Bavail * block}
}
