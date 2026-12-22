//go:build ppc64le
// +build ppc64le

package importer

import (
	"errors"
	"net/url"

	"kubevirt.io/containerized-data-importer/pkg/common"
)

const vddkUnsupported = "not support"

// VDDKDataSource is the data provider for vddk.
type VDDKDataSource struct {
}

func (V VDDKDataSource) Info() (ProcessingPhase, error) {
	panic(vddkUnsupported)
}

func (V VDDKDataSource) Transfer(path string, preallocation bool) (ProcessingPhase, error) {
	panic(vddkUnsupported)
}

func (V VDDKDataSource) TransferFile(fileName string, preallocation bool) (ProcessingPhase, error) {
	panic(vddkUnsupported)
}

func (V VDDKDataSource) GetURL() *url.URL {
	panic(vddkUnsupported)
}

func (V VDDKDataSource) GetTerminationMessage() *common.TerminationMessage {
	panic(vddkUnsupported)
}

func (V VDDKDataSource) Close() error {
	panic(vddkUnsupported)
}

func (V VDDKDataSource) IsDeltaCopy() bool {
	return false
}

func NewVDDKDataSource(cfg VDDKDataSourceConfig) (*VDDKDataSource, error) {
	return nil, errors.New("the ppc64le architecture does not support VDDK")
}

var _ DataSourceInterface = &VDDKDataSource{}
