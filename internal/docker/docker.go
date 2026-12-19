package docker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const ImageName = "nai-box:latest"

type BoxMeta struct {
	Name        string   `json:"name"`
	Container   string   `json:"container"`
	UIPort      int      `json:"ui_port"`
	CDPPort     int      `json:"cdp_port"`
	MirrorPorts []string `json:"mirror_ports,omitempty"`
	Mounts      []string `json:"mounts,omitempty"`
	StartURL    string   `json:"start_url,omitempty"`
	Width       int      `json:"width"`
	Height      int      `json:"height"`
}

func HomeDir() (string, error) {
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".nai"), nil
}

func BoxDir(name string) (string, error) {
	base, err := HomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "boxes", name), nil
}

func SnapshotsDir(box string) (string, error) {
	base, err := HomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "snapshots", box), nil
}

func ContainerName(box string) string {
	return "nai-" + box
}

func SaveMeta(m BoxMeta) error {
	dir, err := BoxDir(m.Name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "meta.json"), b, 0o644)
}

func LoadMeta(name string) (*BoxMeta, error) {
	dir, err := BoxDir(name)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return nil, err
	}
	var m BoxMeta
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func ListMetas() ([]BoxMeta, error) {
	base, err := HomeDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(base, "boxes"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []BoxMeta
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if m, err := LoadMeta(e.Name()); err == nil {
			out = append(out, *m)
		}
	}
	return out, nil
}

func Run(args ...string) (string, error) {
	cmd := exec.Command("docker", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return "", fmt.Errorf("docker %s: %w (%s)", strings.Join(args, " "), err, msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func ImageExists() bool {
	_, err := Run("image", "inspect", ImageName)
	return err == nil
}

func ContainerStatus(name string) string {
	out, err := Run("inspect", "-f", "{{.State.Status}}", ContainerName(name))
	if err != nil {
		return "none"
	}
	return out
}

func Stop(name string) error {
	_, err := Run("stop", "-t", "5", ContainerName(name))
	return err
}

func StartExisting(name string) error {
	_, err := Run("start", ContainerName(name))
	return err
}

func StopAndRemove(name string) error {
	cname := ContainerName(name)
	_, _ = Run("rm", "-f", cname)
	return nil
}

func FindFreePort(preferred int) (int, error) {
	for p := preferred; p < preferred+200; p++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err == nil {
			_ = ln.Close()
			return p, nil
		}
	}
	return 0, fmt.Errorf("no free port found near %d", preferred)
}

func Arch() string {
	out, err := Run("info", "--format", "{{.Architecture}}")
	if err != nil {
		return "arm64"
	}
	switch strings.ToLower(strings.TrimSpace(out)) {
	case "aarch64", "arm64":
		return "arm64"
	case "x86_64", "amd64":
		return "amd64"
	default:
		return "arm64"
	}
}

type UpOptions struct {
	Name        string
	UIPort      int
	CDPPort     int
	MirrorPorts []string
	Mounts      []string
	StartURL    string
	ExtDirs     []string
	Width       int
	Height      int
	Recreate    bool
}

func Up(opts UpOptions) (*BoxMeta, bool, error) {
	status := ContainerStatus(opts.Name)

	// Persistent VM lifecycle: if container already exists and not recreating, reuse it!
	if !opts.Recreate && status != "none" {
		meta, err := LoadMeta(opts.Name)
		if err == nil {
			if status == "running" {
				return meta, true, nil
			}
			if err := StartExisting(opts.Name); err != nil {
				return nil, false, err
			}
			return meta, true, nil
		}
	}

	if !ImageExists() {
		return nil, false, fmt.Errorf("image %s not found — run `nai build` first", ImageName)
	}
	boxDir, err := BoxDir(opts.Name)
	if err != nil {
		return nil, false, err
	}
	homeDir := filepath.Join(boxDir, "home")
	profileDir := filepath.Join(boxDir, "profile")
	extDir := filepath.Join(boxDir, "extensions")
	naiHome, err := HomeDir()
	if err != nil {
		return nil, false, err
	}
	skillsDir := filepath.Join(naiHome, "skills")
	for _, d := range []string{homeDir, profileDir, extDir, skillsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, false, err
		}
	}

	// Remove previous container if recreating
	_ = StopAndRemove(opts.Name)

	uiPort := opts.UIPort
	if uiPort == 0 {
		uiPort, err = FindFreePort(6080)
		if err != nil {
			return nil, false, err
		}
	}
	cdpPort := opts.CDPPort
	if cdpPort == 0 {
		cdpPort, err = FindFreePort(9222)
		if err != nil {
			return nil, false, err
		}
	}
	if opts.Width == 0 {
		opts.Width = 1280
	}
	if opts.Height == 0 {
		opts.Height = 800
	}

	cname := ContainerName(opts.Name)
	args := []string{
		"run", "-d",
		"--name", cname,
		"--shm-size=1g",
		"--add-host=host.docker.internal:host-gateway",
		"-p", fmt.Sprintf("127.0.0.1:%d:6080", uiPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:9222", cdpPort),
		"-v", fmt.Sprintf("%s:/home/nai", homeDir),
		"-v", fmt.Sprintf("%s:/home/nai/.nai/skills:ro", skillsDir),
		"-v", fmt.Sprintf("%s:/data/profile", profileDir),
		"-v", fmt.Sprintf("%s:/data/extensions", extDir),
		"-e", "NAI_BOX_NAME=" + opts.Name,
		"-e", fmt.Sprintf("NAI_WIDTH=%d", opts.Width),
		"-e", fmt.Sprintf("NAI_HEIGHT=%d", opts.Height),
	}
	if len(opts.MirrorPorts) > 0 {
		args = append(args, "-e", "NAI_MIRROR_PORTS="+strings.Join(opts.MirrorPorts, ","))
	}
	if opts.StartURL != "" {
		args = append(args, "-e", "NAI_START_URL="+opts.StartURL)
	}
	for _, m := range opts.Mounts {
		parts := strings.SplitN(m, ":", 2)
		hostP := parts[0]
		contP := "/workspace"
		if len(parts) == 2 && parts[1] != "" {
			contP = parts[1]
		}
		abs, err := filepath.Abs(hostP)
		if err != nil {
			return nil, false, err
		}
		args = append(args, "-v", fmt.Sprintf("%s:%s", abs, contP))
	}
	for i, ed := range opts.ExtDirs {
		abs, err := filepath.Abs(ed)
		if err != nil {
			return nil, false, err
		}
		args = append(args, "-v", fmt.Sprintf("%s:/data/extensions/ext-%d:ro", abs, i))
	}
	args = append(args, ImageName)

	if _, err := Run(args...); err != nil {
		return nil, false, err
	}

	meta := BoxMeta{
		Name:        opts.Name,
		Container:   cname,
		UIPort:      uiPort,
		CDPPort:     cdpPort,
		MirrorPorts: opts.MirrorPorts,
		Mounts:      opts.Mounts,
		StartURL:    opts.StartURL,
		Width:       opts.Width,
		Height:      opts.Height,
	}
	if err := SaveMeta(meta); err != nil {
		return nil, false, err
	}
	return &meta, false, nil
}
