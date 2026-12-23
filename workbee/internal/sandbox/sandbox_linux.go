//go:build linux

package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
)

const (
	linuxHelperEnv       = "WORKBEE_SANDBOX_HELPER"
	linuxHelperConfigEnv = "WORKBEE_SANDBOX_CONFIG"

	landlockCreateRuleset = 444
	landlockAddRule       = 445
	landlockRestrictSelf  = 446
	landlockRulePath      = 1
	landlockVersionFlag   = 1

	landlockAccessExecute    = 1 << 0
	landlockAccessWriteFile  = 1 << 1
	landlockAccessReadFile   = 1 << 2
	landlockAccessReadDir    = 1 << 3
	landlockAccessRemoveDir  = 1 << 4
	landlockAccessRemoveFile = 1 << 5
	landlockAccessMakeChar   = 1 << 6
	landlockAccessMakeDir    = 1 << 7
	landlockAccessMakeReg    = 1 << 8
	landlockAccessMakeSock   = 1 << 9
	landlockAccessMakeFifo   = 1 << 10
	landlockAccessMakeBlock  = 1 << 11
	landlockAccessMakeSym    = 1 << 12
	landlockAccessRefer      = 1 << 13
	landlockAccessTruncate   = 1 << 14

	prSetNoNewPrivs = 38
	openPathFlag    = 0x200000
)

type linuxHelperConfig struct {
	ReadOnly        bool     `json:"readOnly"`
	WorktreeRoot    string   `json:"worktreeRoot"`
	SpillDir        string   `json:"spillDir"`
	ToolCacheDirs   []string `json:"toolCacheDirs,omitempty"`
	MaxMemoryBytes  int64    `json:"maxMemoryBytes"`
	CPUSeconds      uint64   `json:"cpuSeconds"`
	NoFile          uint64   `json:"noFile"`
	AllowUnisolated bool     `json:"allowUnisolated"`
}

func init() {
	if os.Getenv(linuxHelperEnv) != "1" {
		return
	}
	if err := runLinuxHelper(); err != nil {
		fmt.Fprintf(os.Stderr, "sandbox helper: %v\n", err)
		os.Exit(125)
	}
}

func runLinuxHelper() error {
	runtime.LockOSThread()
	raw := os.Getenv(linuxHelperConfigEnv)
	if raw == "" {
		return fmt.Errorf("missing helper configuration")
	}
	var cfg linuxHelperConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return fmt.Errorf("decode helper configuration: %w", err)
	}
	if len(os.Args) < 2 || os.Args[1] == "" {
		return fmt.Errorf("missing target executable")
	}
	if err := applyRlimits(cfg); err != nil {
		return err
	}
	if err := applyLandlock(cfg); err != nil {
		return err
	}
	env := make([]string, 0, len(os.Environ()))
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if key == linuxHelperEnv || key == linuxHelperConfigEnv || childenv.IsSecret(key) {
			continue
		}
		env = append(env, entry)
	}
	if err := syscall.Exec(os.Args[1], os.Args[1:], env); err != nil {
		return fmt.Errorf("exec %q: %w", os.Args[1], err)
	}
	return nil
}

func applyRlimits(cfg linuxHelperConfig) error {
	if cfg.CPUSeconds > 0 {
		if err := lowerRlimit(syscall.RLIMIT_CPU, cfg.CPUSeconds); err != nil {
			return err
		}
	}
	if cfg.NoFile > 0 {
		if err := lowerRlimit(syscall.RLIMIT_NOFILE, cfg.NoFile); err != nil {
			return err
		}
	}
	if cfg.MaxMemoryBytes > 0 {
		if err := lowerRlimit(syscall.RLIMIT_AS, uint64(cfg.MaxMemoryBytes)); err != nil {
			return err
		}
	}
	return nil
}

func lowerRlimit(resource int, value uint64) error {
	var current syscall.Rlimit
	if err := syscall.Getrlimit(resource, &current); err != nil {
		return fmt.Errorf("getrlimit %d: %w", resource, err)
	}
	limit := value
	if limit > current.Max {
		limit = current.Max
	}
	next := syscall.Rlimit{Cur: limit, Max: limit}
	if next.Cur > next.Max {
		next.Cur = next.Max
	}
	if err := syscall.Setrlimit(resource, &next); err != nil {
		return fmt.Errorf("setrlimit %d: %w", resource, err)
	}
	return nil
}

func landlockABI() (int, error) {
	result, _, errno := syscall.Syscall(landlockCreateRuleset, 0, 0, landlockVersionFlag)
	if errno != 0 {
		return 0, errno
	}
	return int(result), nil
}

func applyLandlock(cfg linuxHelperConfig) error {
	abi, err := landlockABI()
	if err != nil {
		if errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.EINVAL) {
			if cfg.AllowUnisolated {
				return nil
			}
			return fmt.Errorf("%w: %v", ErrIsolationUnavailable, err)
		}
		return fmt.Errorf("probe landlock: %w", err)
	}
	if abi < 1 {
		if cfg.AllowUnisolated {
			return nil
		}
		return fmt.Errorf("%w: landlock ABI %d is unsupported", ErrIsolationUnavailable, abi)
	}

	accessFS := uint64((1 << 13) - 1)
	if abi >= 2 {
		accessFS |= landlockAccessRefer
	}
	if abi >= 3 {
		accessFS |= landlockAccessTruncate
	}
	handledNet := uint64(0)
	attrSize := uintptr(8)
	if abi >= 4 {
		handledNet = 3
		attrSize = 16
	}
	attr := struct {
		HandledAccessFS  uint64
		HandledAccessNet uint64
	}{HandledAccessFS: accessFS, HandledAccessNet: handledNet}

	fdValue, _, errno := syscall.Syscall(landlockCreateRuleset, uintptr(unsafe.Pointer(&attr)), attrSize, 0)
	if errno != 0 {
		return fmt.Errorf("landlock create_ruleset: %w", errno)
	}
	rulesetFD := int(fdValue)
	if rulesetFD < 0 {
		return fmt.Errorf("landlock create_ruleset returned invalid descriptor %d", rulesetFD)
	}
	defer syscall.Close(rulesetFD)

	readAccess := uint64(landlockAccessExecute | landlockAccessReadFile | landlockAccessReadDir)
	if err := addLandlockRule(rulesetFD, "/", readAccess); err != nil {
		return err
	}
	devNullAccess := uint64(landlockAccessReadFile | landlockAccessWriteFile)
	if abi >= 3 {
		devNullAccess |= landlockAccessTruncate
	}
	if err := addLandlockRule(rulesetFD, "/dev/null", devNullAccess); err != nil {
		return err
	}
	if cfg.SpillDir != "" && (!cfg.ReadOnly || !isInsideDir(cfg.SpillDir, cfg.WorktreeRoot)) {
		if err := addLandlockRule(rulesetFD, cfg.SpillDir, accessFS); err != nil {
			return err
		}
	}
	if !cfg.ReadOnly && cfg.WorktreeRoot != "" {
		if err := addLandlockRule(rulesetFD, cfg.WorktreeRoot, accessFS); err != nil {
			return err
		}
	}
	for _, dir := range cfg.ToolCacheDirs {
		if dir == "" {
			continue
		}
		if err := addLandlockRule(rulesetFD, dir, accessFS); err != nil {
			return err
		}
	}
	if errno := restrictLandlock(rulesetFD); errno != 0 {
		return fmt.Errorf("landlock restrict_self: %w", errno)
	}
	return nil
}

type landlockPathBeneathAttr struct {
	AllowedAccess uint64
	ParentFD      int32
}

func addLandlockRule(rulesetFD int, path string, access uint64) error {
	pathFD, err := syscall.Open(path, openPathFlag|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) && path == "/dev/null" {
			return nil
		}
		return fmt.Errorf("landlock open %q: %w", path, err)
	}
	defer syscall.Close(pathFD)
	rule := landlockPathBeneathAttr{AllowedAccess: access, ParentFD: int32(pathFD)}
	_, _, errno := syscall.Syscall6(landlockAddRule, uintptr(rulesetFD), landlockRulePath, uintptr(unsafe.Pointer(&rule)), 0, 0, 0)
	if errno != 0 {
		return fmt.Errorf("landlock add_rule %q: %w", path, errno)
	}
	return nil
}

func restrictLandlock(rulesetFD int) syscall.Errno {
	if _, _, errno := syscall.Syscall(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0); errno != 0 {
		return errno
	}
	if _, _, errno := syscall.Syscall(landlockRestrictSelf, uintptr(rulesetFD), 0, 0); errno != 0 {
		return errno
	}
	return 0
}

// Probe reports whether the kernel supports Landlock filesystem rules.
func Probe() error {
	abi, err := landlockABI()
	if err != nil {
		return fmt.Errorf("sandbox: landlock unavailable: %w", err)
	}
	if abi < 1 {
		return fmt.Errorf("sandbox: landlock ABI %d is unsupported", abi)
	}
	return nil
}

type linuxIsolation struct {
	self     string
	config   string
	enforced bool
}

func newPlatformIsolation(p Policy, program string, argv []string) (platformIsolation, error) {
	enforced := true
	if err := Probe(); err != nil {
		if !p.AllowUnisolated {
			return nil, fmt.Errorf("%w: %v", ErrIsolationUnavailable, err)
		}
		enforced = false
	}
	cacheDirs, err := existingToolCacheLeafDirs(p)
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("sandbox: locate helper executable: %w", err)
	}
	absSelf, err := filepath.Abs(self)
	if err != nil {
		return nil, fmt.Errorf("sandbox: resolve helper executable: %w", err)
	}
	cpuSeconds := uint64(math.Ceil(p.DefaultTimeout.Seconds())) + 1
	config := linuxHelperConfig{
		ReadOnly:        p.IsReadOnly(),
		WorktreeRoot:    p.WorktreeRoot,
		SpillDir:        p.SpillDir,
		ToolCacheDirs:   cacheDirs,
		MaxMemoryBytes:  p.MaxMemoryBytes,
		CPUSeconds:      cpuSeconds,
		NoFile:          1024,
		AllowUnisolated: p.AllowUnisolated,
	}
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("sandbox: encode helper configuration: %w", err)
	}
	return &linuxIsolation{self: absSelf, config: string(data), enforced: enforced}, nil
}

func (l *linuxIsolation) enforcesIsolation() bool { return l.enforced }

func (l *linuxIsolation) wrap(cmd *exec.Cmd) error {
	target := cmd.Path
	rest := append([]string(nil), cmd.Args[1:]...)
	cmd.Path = l.self
	cmd.Args = append([]string{l.self, target}, rest...)
	filtered := make([]string, 0, len(cmd.Env)+2)
	for _, entry := range cmd.Env {
		key, _, _ := strings.Cut(entry, "=")
		if key == linuxHelperEnv || key == linuxHelperConfigEnv || childenv.IsSecret(key) {
			continue
		}
		filtered = append(filtered, entry)
	}
	cmd.Env = append(filtered, linuxHelperEnv+"=1", linuxHelperConfigEnv+"="+l.config)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

func (l *linuxIsolation) afterStart(cmd *exec.Cmd) error {
	return nil
}

func (l *linuxIsolation) terminate(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

func (l *linuxIsolation) cleanup() {}

func detectOOM(ps *os.ProcessState) bool {
	if ps == nil {
		return false
	}
	status, ok := ps.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return false
	}
	return status.Signal() == syscall.SIGKILL
}
