package sysmon

import (
	"path/filepath"
	"strings"
	"syscall"
)

// Volume : un système de fichiers à surveiller, désigné par un chemin qui
// s'y trouve.
type Volume struct {
	Name, Path string
	// Note : précision affichée (« espace réel » du disque Windows sous WSL).
	Note string
}

// VolumeUsage : l'espace d'un volume, en octets.
type VolumeUsage struct {
	Volume
	Total, Free, Used uint64
	Err               string
}

// Usage mesure l'espace d'un volume (statfs). Free est l'espace disponible
// pour un utilisateur ordinaire.
func Usage(v Volume) VolumeUsage {
	u := VolumeUsage{Volume: v}
	var st syscall.Statfs_t
	if err := syscall.Statfs(v.Path, &st); err != nil {
		u.Err = err.Error()
		return u
	}
	bsize := uint64(st.Bsize)
	u.Total = uint64(st.Blocks) * bsize
	u.Free = uint64(st.Bavail) * bsize
	if u.Free > u.Total {
		u.Free = u.Total
	}
	u.Used = u.Total - u.Free
	return u
}

// IsWSL : le noyau est celui de WSL (contenu de /proc/sys/kernel/osrelease).
func IsWSL(osrelease string) bool {
	return strings.Contains(strings.ToLower(osrelease), "microsoft")
}

// WindowsDrive : le disque C: vu depuis WSL.
const WindowsDrive = "/mnt/c"

// DefaultVolumes : le dossier de Jarvis (~/.jarvis), le dépôt et le dossier
// de travail, sans doublon ; sous WSL, le disque Windows, dont l'espace est
// le vrai (le disque virtuel de WSL y grossit).
func DefaultVolumes(home, moduleDir, workDir string, isWSL bool, exists func(string) bool) []Volume {
	var out []Volume
	seen := map[string]bool{}
	add := func(name, path, note string) {
		if path == "" {
			return
		}
		path = filepath.Clean(path)
		if seen[path] {
			return
		}
		seen[path] = true
		out = append(out, Volume{Name: name, Path: path, Note: note})
	}
	if home != "" {
		add("Dossier de Jarvis", filepath.Join(home, ".jarvis"), "")
	}
	add("Dépôt", moduleDir, "")
	add("Dossier de travail", workDir, "")
	if isWSL && exists(WindowsDrive) {
		add("Disque Windows (C:)", WindowsDrive, "espace réel : le disque de WSL y est stocké")
	}
	return out
}
