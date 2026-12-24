package providerplugin

import (
	"context"
	"time"

	proto "eucli-box/pkg/providerplugin"
	"eucli-box/pkg/types"
)

func (s *system) ensureResidentSession(ctx context.Context, record pluginRecord) (*session, error) {
	pluginID := record.manifest.ID
	s.mu.Lock()
	if existing := s.residents[pluginID]; existing != nil {
		s.mu.Unlock()
		return existing, nil
	}
	s.mu.Unlock()
	if err := s.migratePluginData(record.executable, record.directory, record.dataDirectory); err != nil {
		return nil, err
	}
	instance, err := s.startRecordSession(record)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if existing := s.residents[pluginID]; existing != nil {
		s.mu.Unlock()
		_ = instance.stop(context.Background())
		return existing, nil
	}
	s.residents[pluginID] = instance
	s.mu.Unlock()
	s.setFailure(pluginID, "")
	go s.watchResident(pluginID, instance)
	return instance, nil
}

func (s *system) startRecordSession(record pluginRecord) (*session, error) {
	return startSession(sessionConfig{
		pluginID:      record.manifest.ID,
		hostVersion:   s.boxVersion,
		executable:    record.executable,
		directory:     record.directory,
		dataDirectory: record.dataDirectory,
		defaultConfig: copyMap(record.defaultConfig),
		timeout:       s.timeout,
		stopTimeout:   time.Duration(record.manifest.Hosting.StopTimeoutMs) * time.Millisecond,
		onEvent:       s.onEvent,
	})
}

func (s *system) watchResident(pluginID string, instance *session) {
	<-instance.done
	s.mu.Lock()
	if s.residents[pluginID] == instance {
		delete(s.residents, pluginID)
	}
	shuttingDown := s.shuttingDown
	s.mu.Unlock()
	if instance.stoppingByHost() || shuttingDown {
		return
	}
	if s.getFailure(pluginID) == "" {
		s.setFailure(pluginID, "供应商插件进程非预期退出："+failureText(instance.failureError()))
	}
	s.restartResident(pluginID)
}

func (s *system) restartResident(pluginID string) {
	restartTimer := time.NewTimer(restartDelay)
	<-restartTimer.C
	restartTimer.Stop()
	s.mu.Lock()
	shuttingDown := s.shuttingDown
	s.mu.Unlock()
	if shuttingDown {
		return
	}
	index, err := s.discover(context.Background())
	if err != nil {
		return
	}
	record, ok := index.find(pluginID)
	if !ok || !record.enabled || record.status != types.ProviderPluginStatusActive {
		return
	}
	if !record.manifest.Hosting.Resident || record.manifest.Hosting.Restart != types.ProviderPluginRestartOnFailure {
		return
	}
	if s.activityFor(pluginID).runningSnapshot() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	if _, err := s.ensureResidentSession(ctx, record); err != nil {
		s.setFailure(pluginID, err.Error())
	}
}

func (s *system) withSessionUnary(ctx context.Context, record pluginRecord, message proto.Message, timeout time.Duration) (proto.Message, error) {
	if record.manifest.Hosting.Resident {
		instance, err := s.ensureResidentSession(ctx, record)
		if err != nil {
			return proto.Message{}, err
		}
		reply, err := instance.callUnary(ctx, message, timeout)
		if err != nil && fatalInvokeFailure(err) {
			instance.kill()
		}
		return reply, err
	}
	if err := s.migratePluginData(record.executable, record.directory, record.dataDirectory); err != nil {
		return proto.Message{}, err
	}
	instance, err := s.startRecordSession(record)
	if err != nil {
		return proto.Message{}, err
	}
	defer func() { _ = instance.stop(context.Background()) }()
	return instance.callUnary(ctx, message, timeout)
}

func (s *system) withSessionStream(ctx context.Context, record pluginRecord, message proto.Message, idleTimeout time.Duration, onChunk types.HTTPStreamHandler) (types.HTTPResponse, error) {
	if record.manifest.Hosting.Resident {
		instance, err := s.ensureResidentSession(ctx, record)
		if err != nil {
			return types.HTTPResponse{}, err
		}
		resp, err := instance.callStream(ctx, message, idleTimeout, onChunk)
		if err != nil && fatalInvokeFailure(err) {
			instance.kill()
		}
		return resp, err
	}
	if err := s.migratePluginData(record.executable, record.directory, record.dataDirectory); err != nil {
		return types.HTTPResponse{}, err
	}
	instance, err := s.startRecordSession(record)
	if err != nil {
		return types.HTTPResponse{}, err
	}
	defer func() { _ = instance.stop(context.Background()) }()
	return instance.callStream(ctx, message, idleTimeout, onChunk)
}

func (s *system) stopResidentSession(ctx context.Context, pluginID string) error {
	s.mu.Lock()
	instance := s.residents[pluginID]
	delete(s.residents, pluginID)
	s.mu.Unlock()
	if instance == nil {
		return nil
	}
	return instance.stop(ctx)
}

func (s *system) stopAllResident(ctx context.Context) {
	s.mu.Lock()
	instances := make([]*session, 0, len(s.residents))
	for _, instance := range s.residents {
		instances = append(instances, instance)
	}
	s.residents = map[string]*session{}
	s.mu.Unlock()
	for _, instance := range instances {
		_ = instance.stop(ctx)
	}
}

func failureText(err error) string {
	if err == nil {
		return "控制通道已断开"
	}
	return err.Error()
}
