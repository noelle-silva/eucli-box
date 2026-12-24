package datastorage

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"eucli-box/pkg/types"
)

type rootIndex[T any] struct {
	Items []T `json:"items"`
}

type sessionRoleIndex struct {
	Folders []roleFolder `json:"folders"`
}

type roleFolder struct {
	ID string `json:"id"`
}

type workspaceRoleSessionIndex struct {
	Roles []roleFolder `json:"roles"`
}

func (s *system) RebuildIndexes(ctx context.Context) error {
	if err := s.rebuildRoleIndex(ctx); err != nil {
		return err
	}
	if err := s.rebuildWorkspaceIndex(ctx); err != nil {
		return err
	}
	if err := s.rebuildProviderIndex(ctx); err != nil {
		return err
	}
	if err := s.rebuildToolIndex(ctx); err != nil {
		return err
	}
	if err := s.rebuildStickerIndexes(ctx); err != nil {
		return err
	}
	if err := s.rebuildSessionIndexes(ctx); err != nil {
		return err
	}
	if err := s.rebuildRequestRecordIndex(ctx); err != nil {
		return err
	}
	return s.rebuildRecycleIndex(ctx)
}

func (s *system) rebuildRoleIndex(ctx context.Context) error {
	s.entityMu.Lock()
	defer s.entityMu.Unlock()
	return s.rebuildRoleIndexLocked(ctx)
}

func (s *system) rebuildRoleIndexLocked(ctx context.Context) error {
	roles, err := s.ListRoles(ctx)
	if err != nil {
		return err
	}
	return writeIndex(ctx, filepath.Join(s.paths.rolesRoot(), "index.json"), rootIndex[types.RoleSummary]{Items: roles})
}

func (s *system) rebuildProviderIndex(ctx context.Context) error {
	s.entityMu.Lock()
	defer s.entityMu.Unlock()
	return s.rebuildProviderIndexLocked(ctx)
}

func (s *system) rebuildProviderIndexLocked(ctx context.Context) error {
	providers, err := s.ListProviders(ctx)
	if err != nil {
		return err
	}
	return writeIndex(ctx, filepath.Join(s.paths.providersRoot(), "index.json"), rootIndex[types.ProviderSummary]{Items: providers})
}

func (s *system) toolIndexFile() string {
	root := s.paths.toolProgramsRoot()
	if s.paths.managedToolPrograms() {
		root = s.paths.toolDataRoot()
	}
	return filepath.Join(root, "index.json")
}

func (s *system) rebuildToolIndex(ctx context.Context) error {
	s.entityMu.Lock()
	defer s.entityMu.Unlock()
	return s.rebuildToolIndexLocked(ctx)
}

func (s *system) rebuildToolIndexLocked(ctx context.Context) error {
	tools, err := s.ListTools(ctx)
	if err != nil {
		return err
	}
	return writeIndex(ctx, s.toolIndexFile(), rootIndex[types.ToolSummary]{Items: tools})
}

func (s *system) rebuildRecycleIndex(ctx context.Context) error {
	s.recycleMu.Lock()
	defer s.recycleMu.Unlock()
	return rebuildRecycleIndexLocked(ctx, s.paths)
}

func rebuildRecycleIndexLocked(ctx context.Context, paths paths) error {
	records, err := readRecycleRecords(ctx, paths.recycleRoot())
	if err != nil {
		return err
	}
	sortRecycleRecords(records)
	return writeIndex(ctx, filepath.Join(paths.recycleRoot(), "index.json"), rootIndex[types.RecycleRecord]{Items: records})
}

func writeIndex(ctx context.Context, target string, value any) error {
	if err := writeJSONDerived(ctx, target, value); err != nil {
		return storageIndexFailed("failed to write index", err)
	}
	return nil
}

func writeIndexIfChanged(ctx context.Context, target string, value any) (bool, error) {
	changed, err := writeJSONDerivedIfChanged(ctx, target, value)
	if err != nil {
		return false, storageIndexFailed("failed to write index", err)
	}
	return changed, nil
}

func readObjects[T any](ctx context.Context, root string) ([]T, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, storageReadFailed("failed to scan object directory", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	objects, err := mapConcurrent(ctx, names, func(ctx context.Context, name string) (T, bool, error) {
		var zero T
		dataFile := filepath.Join(root, name, "data.json")
		if !dataFileExists(dataFile) {
			return zero, false, nil
		}
		object, err := readJSON[T](ctx, dataFile)
		if err != nil {
			return zero, false, err
		}
		return object, true, nil
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, storageReadFailed("scan cancelled", err)
		}
		return nil, err
	}
	return objects, nil
}

func readRecycleRecords(ctx context.Context, root string) ([]types.RecycleRecord, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, storageReadFailed("failed to scan recycle directory", err)
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			ids = append(ids, entry.Name())
		}
	}
	return loadRecycleRecordsByIDs(ctx, root, ids)
}
