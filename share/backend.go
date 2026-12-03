package share

import (
	"fmt"
	"os"

	"github.com/3xport/servesmb/pkg/protocol"
	smbserver "github.com/3xport/servesmb/pkg/server"
	"github.com/3xport/servesmb/pkg/shares"
	"github.com/spf13/afero"
)

func (s *Server) newBackend(o Options) (*smbserver.SMBServer, *os.Root, error) {
	root, err := os.OpenRoot(o.Dir)
	if err != nil {
		return nil, nil, fmt.Errorf("打开共享目录失败：%w", err)
	}
	manager := shares.NewShareManager(o.Dir)
	var filesystem afero.Fs = shareFS{Root: root, foldCase: o.ReadOnly}
	if o.ReadOnly {
		filesystem = afero.NewReadOnlyFs(filesystem)
	}
	if err := manager.AddShareWithFs(&protocol.Share{
		Name: o.Share, Path: ".", ReadOnly: o.ReadOnly,
	}, filesystem); err != nil {
		root.Close()
		return nil, nil, err
	}
	backend, err := smbserver.NewSMBServer(&smbserver.Config{
		ServerName: "SMBSHARE", Domain: "WORKGROUP", EnableSMB2: true, EnableSMB3: true,
		Users:        map[string]smbserver.AuthConfig{o.User: {Password: o.Pass}},
		ShareManager: manager, Hooks: &eventLog{server: s},
	})
	if err != nil {
		root.Close()
		return nil, nil, err
	}
	return backend, root, nil
}
