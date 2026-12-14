package storage

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"forgeci/internal/config"
)

// FromConfig builds the artifact provider described by server configuration.
// A local primary with a remote mirror is the recommended default.
func FromConfig(cfg *config.ArtifactsCfg, logger *slog.Logger) (Provider, error) {
	primary, err := buildProvider(cfg.Provider, cfg.LocalDir, cfg.Remote, logger)
	if err != nil {
		return nil, err
	}
	if cfg.Remote == nil {
		return primary, nil
	}
	remote, err := buildRemote(cfg.Remote, logger)
	if err != nil {
		return nil, err
	}
	if remote == nil {
		return primary, nil
	}
	return NewMirror(primary, remote, logger), nil
}

func buildRemote(cfg *config.RemoteStorageCfg, logger *slog.Logger) (Provider, error) {
	if cfg == nil || cfg.Provider == "" {
		return nil, nil
	}
	switch cfg.Provider {
	case "http":
		return NewHTTP(cfg.URL, 0)
	case "ftp", "ftps":
		return NewFTP(FTPConfig{
			Address:  cfg.FTPAddress,
			User:     cfg.FTPUser,
			Password: cfg.FTPPassword,
			BasePath: cfg.FTPBasePath,
			TLS:      cfg.Provider == "ftps",
			Insecure: cfg.FTPInsecure,
		})
	case "s3":
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return NewS3(ctx, S3Config{
			Endpoint:     cfg.S3Endpoint,
			Region:       cfg.S3Region,
			Bucket:       cfg.S3Bucket,
			Prefix:       cfg.S3Prefix,
			AccessKey:    cfg.S3AccessKey,
			SecretKey:    cfg.S3SecretKey,
			UsePathStyle: cfg.S3PathStyle,
		})
	default:
		return nil, fmt.Errorf("unknown remote storage provider %q", cfg.Provider)
	}
}

func buildProvider(kind, localDir string, remote *config.RemoteStorageCfg, logger *slog.Logger) (Provider, error) {
	switch kind {
	case "", "local":
		return NewLocal(localDir)
	case "s3":
		if remote == nil {
			return nil, fmt.Errorf("s3 primary storage requires an s3 section")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return NewS3(ctx, S3Config{
			Endpoint:     remote.S3Endpoint,
			Region:       remote.S3Region,
			Bucket:       remote.S3Bucket,
			Prefix:       remote.S3Prefix,
			AccessKey:    remote.S3AccessKey,
			SecretKey:    remote.S3SecretKey,
			UsePathStyle: remote.S3PathStyle,
		})
	case "ftp", "ftps":
		if remote == nil {
			return nil, fmt.Errorf("%s primary storage requires an ftp section", kind)
		}
		return NewFTP(FTPConfig{
			Address:  remote.FTPAddress,
			User:     remote.FTPUser,
			Password: remote.FTPPassword,
			BasePath: remote.FTPBasePath,
			TLS:      kind == "ftps",
			Insecure: remote.FTPInsecure,
		})
	default:
		return nil, fmt.Errorf("unknown storage provider %q", kind)
	}
}
