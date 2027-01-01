package main

import (
	"io"
	"log/slog"

	"github.com/JulianAndrieux/Jarvis/internal/logging"
)

// setupLogging construit le journal de l'application vers w. main l'installe
// par slog.SetDefault : les log.Printf des paquets non encore migrés passent
// alors par le même handler (même format, sans attributs de portée).
func setupLogging(w io.Writer, lf logFlags) (*slog.Logger, error) {
	return logging.New(w, lf.Format)
}
