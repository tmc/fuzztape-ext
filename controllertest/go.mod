module github.com/tmc/fuzztape-ext/controllertest

go 1.26.0

require (
	github.com/tmc/fuzztape v0.5.0
	github.com/tmc/fuzztape-ext v0.0.0
	k8s.io/api v0.37.0
	k8s.io/apiextensions-apiserver v0.37.0
	k8s.io/apimachinery v0.37.0
	k8s.io/client-go v0.37.0
	sigs.k8s.io/controller-runtime v0.25.2
)

require github.com/prometheus/common v0.70.1 // indirect
