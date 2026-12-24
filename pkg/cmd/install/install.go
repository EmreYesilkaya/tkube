package install

import (
	"com.github.tunahansezen/tkube/pkg/cmd"
	cfg "com.github.tunahansezen/tkube/pkg/config"
	"com.github.tunahansezen/tkube/pkg/config/model"
	"com.github.tunahansezen/tkube/pkg/core"
	"github.com/spf13/cobra"
)

const (
	fSkipWorkers = "skip-workers"
)

var (
	skipWorkers, harborOnly bool
	configureUFW            bool
)

// Cmd represents the purge command
var Cmd = &cobra.Command{
	Use:   "install",
	Short: "Install kubernetes",
	Long:  `Install kubernetes`,
	PreRun: func(cmd *cobra.Command, args []string) {
		core.PreRun()
	},
	Run: func(cmd *cobra.Command, args []string) {
		kubeNodes := cfg.DeploymentCfg.GetKubeNodes()
		if skipWorkers {
			kubeNodes = cfg.DeploymentCfg.GetMasterKubeNodes()
		}
		var nodes model.KubeNodes
		nodes.Nodes = kubeNodes
		core.CheckHarbor(harborOnly, skipWorkers)
		if !harborOnly {
			core.CheckLonghornUI()
		}
		if configureUFW {
			core.ConfigureClusterUFW(nodes)
		}
		if harborOnly {
			core.EnsureClusterContext(cfg.DeploymentCfg.GetMasterKubeNodes()[0].IP)
			core.CheckHarborStorage()
		} else if !core.ResumeInstall(nodes) {
			core.Install(nodes, false)
		}
		core.InstallHarbor()
	},
}

func init() {
	cmd.RootCmd.AddCommand(Cmd)
	Cmd.Flags().BoolVar(&configureUFW, "configure-ufw", false, "Allow cluster traffic on active UFW hosts using the configured IPv4 nodes and pod subnet")
	Cmd.Flags().BoolVar(&harborOnly, "harbor-only", false, "Configure Harbor on an existing cluster without reinstalling Kubernetes")
	Cmd.Flags().BoolVarP(&skipWorkers, fSkipWorkers, "", false, "Skip worker nodes kubernetes installation")
}
