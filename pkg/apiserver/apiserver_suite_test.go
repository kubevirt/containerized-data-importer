package apiserver_test

import (
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = BeforeSuite(func() {
	os.Setenv("KUBE_FEATURE_WatchListClient", "false")
})

var _ = AfterSuite(func() {
	os.Unsetenv("KUBE_FEATURE_WatchListClient")
})

func TestApiserver(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "API Server Suite")
}
