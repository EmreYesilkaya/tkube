package core

import (
	"testing"

	cfg "com.github.tunahansezen/tkube/pkg/config"
	"com.github.tunahansezen/tkube/pkg/config/model"
)

func TestLonghornUIHelmArgs(t *testing.T) {
	saved := cfg.DeploymentCfg.Longhorn
	defer func() { cfg.DeploymentCfg.Longhorn = saved }()
	for port, want := range map[int]string{
		0:     " --set service.ui.type=ClusterIP --set service.ui.nodePort=null",
		31081: " --set service.ui.type=NodePort --set service.ui.nodePort=31081",
	} {
		cfg.DeploymentCfg.Longhorn = model.Longhorn{Enabled: true, NodePort: port}
		if got := getLonghornHelmArgs(nil); got != want {
			t.Errorf("nodePort %d: got %q, want %q", port, got, want)
		}
	}
}
