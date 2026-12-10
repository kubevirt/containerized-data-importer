/*
Copyright 2018 The CDI Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/containers/image/v5/docker"
	"github.com/containers/image/v5/manifest"
	"github.com/containers/image/v5/oci/archive"
	"github.com/containers/image/v5/pkg/blobinfocache"
	"github.com/containers/image/v5/types"

	"k8s.io/klog/v2"

	cdiv1 "kubevirt.io/containerized-data-importer-api/pkg/apis/core/v1beta1"
	"kubevirt.io/containerized-data-importer/pkg/common"
	"kubevirt.io/containerized-data-importer/pkg/util"
)

const (
	// containerDiskImageDir - Expected disk image location in container image as described in
	// https://github.com/kubevirt/kubevirt/blob/main/docs/container-register-disks.md
	containerDiskImageDir = "disk"
)

// RegistryDataSource is the struct containing the information needed to import from a registry data source.
// Sequence of phases:
// 1. Info -> Transfer
// 2. Transfer -> Convert
type RegistryDataSource struct {
	endpoint          string
	accessKey         string
	secKey            string
	imageArchitecture string
	layer             *cdiv1.LayerSelector // nil for a container image
	certDir           string
	insecureTLS       bool
	imageDir          string
	pullMethod        string
	imageRootDir      string
	envFile           string
	//The discovered image file in scratch space.
	url *url.URL
	//The discovered image info from the registry.
	info *types.ImageInspectInfo
}

// NewRegistryDataSource creates a new instance of the Registry Data Source.
func NewRegistryDataSource(endpoint, accessKey, secKey, imageArchitecture, layerMatchAnnotationsJSON, certDir, pullMethod, imageRootDir, envFile string, insecureTLS bool) (*RegistryDataSource, error) {
	layer, err := parseLayerSelector(layerMatchAnnotationsJSON)
	if err != nil {
		return nil, err
	}
	allCertDir, err := CreateCertificateDir(certDir)
	if err != nil {
		klog.Infof("Error creating allCertDir %v", err)
		if allCertDir != "/" {
			err = os.RemoveAll(allCertDir)
			if err != nil {
				klog.Errorf("Unable to clean up all cert dir %v", err)
			}
		}
		allCertDir = certDir
	}
	return &RegistryDataSource{
		endpoint:          endpoint,
		accessKey:         accessKey,
		secKey:            secKey,
		imageArchitecture: imageArchitecture,
		layer:             layer,
		certDir:           allCertDir,
		pullMethod:        pullMethod,
		imageRootDir:      imageRootDir,
		envFile:           envFile,
		insecureTLS:       insecureTLS,
	}, nil
}

func parseLayerSelector(matchAnnotationsJSON string) (*cdiv1.LayerSelector, error) {
	if matchAnnotationsJSON == "" {
		return nil, nil
	}
	var matchAnnotations map[string]string
	if err := json.Unmarshal([]byte(matchAnnotationsJSON), &matchAnnotations); err != nil {
		return nil, fmt.Errorf("invalid layer match annotations %q: %w", matchAnnotationsJSON, err)
	}
	if len(matchAnnotations) == 0 {
		return nil, nil
	}
	return &cdiv1.LayerSelector{MatchAnnotations: matchAnnotations}, nil
}

// Info is called to get initial information about the data. No information available for registry currently.
func (rd *RegistryDataSource) Info() (ProcessingPhase, error) {
	return ProcessingPhaseTransferScratch, nil
}

// Transfer is called to transfer the data from the source registry to a temporary location.
func (rd *RegistryDataSource) Transfer(path string, preallocation bool) (ProcessingPhase, error) {
	if rd.pullMethod == string(cdiv1.RegistryPullNode) {
		return rd.useNodePulledImage()
	}
	return rd.copyImageToScratch(path, preallocation)
}

func (rd *RegistryDataSource) useNodePulledImage() (ProcessingPhase, error) {
	if rd.imageRootDir == "" {
		return ProcessingPhaseError, errors.New("ImporterImageRootDir environment variable is empty")
	}
	if isBootcImage(rd.imageRootDir) {
		klog.Errorf("bootc image detected: this image contains an ostree-based bootable OS and cannot be imported as a regular container disk; bootc-to-disk conversion is not yet implemented")
		return ProcessingPhaseError, ErrBootcImageDetected
	}
	rd.imageDir = filepath.Join(rd.imageRootDir, containerDiskImageDir)
	return rd.locateImage()
}

func (rd *RegistryDataSource) copyImageToScratch(path string, preallocation bool) (ProcessingPhase, error) {
	rd.imageDir = filepath.Join(path, containerDiskImageDir)
	if err := CleanAll(rd.imageDir); err != nil {
		return ProcessingPhaseError, err
	}
	size, err := GetAvailableSpace(path)
	if err != nil {
		return ProcessingPhaseError, err
	}
	if size <= int64(0) {
		// Path provided is invalid.
		return ProcessingPhaseError, ErrInvalidPath
	}
	klog.V(1).Infof("Copying registry image to scratch space.")
	rd.info, err = rd.copyImage(path, containerDiskImageDir, preallocation)
	if err != nil {
		return ProcessingPhaseError, fmt.Errorf("Failed to read registry image: %w", err)
	}
	return rd.locateImage()
}

func (rd *RegistryDataSource) locateImage() (ProcessingPhase, error) {
	imageFile, err := getImageFileName(rd.imageDir)
	if err != nil {
		return ProcessingPhaseError, fmt.Errorf("Cannot locate image file: %w", err)
	}
	// imageFile and rd.imageDir are both valid, thus the Join will be valid, and the parse will work, no need to check for parse errors
	rd.url, _ = url.Parse(filepath.Join(rd.imageDir, imageFile))
	klog.V(3).Infof("Successfully found file. VM disk image filename is %s", rd.url.String())
	return ProcessingPhaseConvert, nil
}

func isBootcImage(basePath string) bool {
	for _, dir := range []string{"/sysroot", "/ostree"} {
		if fi, err := os.Stat(filepath.Join(basePath, dir)); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}

// TransferFile is called to transfer the data from the source to the passed in file.
func (rd *RegistryDataSource) TransferFile(fileName string, preallocation bool) (ProcessingPhase, error) {
	return ProcessingPhaseError, errors.New("Transferfile should not be called")
}

// GetURL returns the url that the data processor can use when converting the data.
func (rd *RegistryDataSource) GetURL() *url.URL {
	return rd.url
}

// GetTerminationMessage returns data to be serialized and used as the termination message of the importer.
func (rd *RegistryDataSource) GetTerminationMessage() *common.TerminationMessage {
	if rd.pullMethod == string(cdiv1.RegistryPullNode) {
		if rd.envFile == "" {
			klog.Errorf("ImporterEnvFile environment variable is empty")
			return nil
		}
		data, err := os.ReadFile(rd.envFile)
		if err != nil {
			klog.Errorf("Failed to read env file: %v", err)
			return nil
		}
		klog.V(1).Infof("Found env file: %s", rd.envFile)
		envString := strings.Split(strings.TrimSpace(string(data)), "\n")
		return &common.TerminationMessage{
			Labels: envsToLabels(envString),
		}
	}
	if rd.info == nil {
		return nil
	}
	return &common.TerminationMessage{
		Labels: envsToLabels(rd.info.Env),
	}
}

// Close closes any readers or other open resources.
func (rd *RegistryDataSource) Close() error {
	// No-op, no open readers
	return nil
}

func getImageFileName(dir string) (string, error) {
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		klog.Errorf("image directory does not exist")
		return "", errors.New("image directory does not exist")
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		klog.Errorf("Error reading directory")
		return "", fmt.Errorf("image file does not exist in image directory: %w", err)
	}

	if len(entries) == 0 {
		klog.Errorf("image file does not exist in image directory - directory is empty ")
		return "", errors.New("image file does not exist in image directory - directory is empty")
	}

	if len(entries) > 1 {
		klog.Errorf("image directory contains more than one file")
		return "", errors.New("image directory contains more than one file")
	}

	fileinfo := entries[0]
	if fileinfo.IsDir() {
		klog.Errorf("image file does not exist in image directory contains another directory ")
		return "", errors.New("image directory contains another directory")
	}

	filename := fileinfo.Name()

	if len(strings.TrimSpace(filename)) == 0 {
		klog.Errorf("image file does not exist in image directory - file has no name ")
		return "", errors.New("image file does has no name")
	}

	klog.V(1).Infof("VM disk image filename is %s", filename)

	return filename, nil
}

// CreateCertificateDir creates a common certificate dir
func CreateCertificateDir(registryCertDir string) (string, error) {
	allCerts := "/tmp/all_certs"
	if err := os.MkdirAll(allCerts, 0700); err != nil {
		return allCerts, err
	}

	if _, err := os.Stat(common.ImporterProxyCertDir); err == nil {
		klog.Info("Copying proxy certs")
		if err := collectCerts(common.ImporterProxyCertDir, allCerts, "proxy-"); err != nil {
			return allCerts, err
		}
	}

	trustedCADir, _ := util.ParseEnvVar(common.ImporterTrustedCADirVar, false)
	if trustedCADir != "" {
		klog.Info("Copying trusted CA certs")
		if err := collectCerts(trustedCADir, allCerts, "trusted-ca-"); err != nil {
			return allCerts, err
		}
	}

	if registryCertDir == "" {
		klog.Info("Registry certs directory not configured")
		return allCerts, nil
	}

	klog.Info("Copying registry certs")
	if err := collectCerts(registryCertDir, allCerts, ""); err != nil {
		return allCerts, err
	}
	return allCerts, nil
}

func collectCerts(certDir, targetDir, targetPrefix string) error {
	objects, err := os.ReadDir(certDir)
	if err != nil {
		return err
	}

	for _, obj := range objects {
		if obj.IsDir() || strings.HasPrefix(obj.Name(), ".") {
			continue
		}

		if !strings.HasSuffix(obj.Name(), ".crt") && !strings.HasSuffix(obj.Name(), ".pem") {
			klog.Warningf("Unable to collect cert: %s Must have file extension .crt or .pem", obj.Name())
			continue
		}

		targetName := targetPrefix + obj.Name()
		ext := filepath.Ext(targetName)

		// the containers library is currently filtering out any certs that don't have .crt file extension
		// https://github.com/containers/image/blob/df7e80d2d19872b61f352a8a182ec934dc0c2346/pkg/tlsclientconfig/tlsclientconfig.go#L36
		//
		// Normalize the extension so .pem certs can be accepted.
		switch ext {
		case ".crt":
			// has required extension
		case "":
			targetName += ".crt"
		default:
			targetName = strings.TrimSuffix(targetName, ext) + ".crt"
		}

		// Different source names can normalize to the same name, e.g. bundle.pem
		// and bundle.crt. Add a numbered suffix rather than overwrite an existing entry.
		stem := strings.TrimSuffix(targetName, ".crt")
		for suffix := 0; ; suffix++ {
			name := targetName
			if suffix > 0 {
				name = fmt.Sprintf("%s-%d.crt", stem, suffix)
			}
			err := os.Symlink(filepath.Join(certDir, obj.Name()), filepath.Join(targetDir, name))
			if os.IsExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			break
		}
	}
	return nil
}

func buildSourceContext(accessKey, secKey, imageArchitecture, certDir string, insecureRegistry bool) *types.SystemContext {
	ctx := &types.SystemContext{}
	if accessKey != "" && secKey != "" {
		ctx.DockerAuthConfig = &types.DockerAuthConfig{
			Username: accessKey,
			Password: secKey,
		}
	}
	if certDir != "" {
		ctx.DockerCertPath = certDir
		ctx.DockerDaemonCertPath = certDir
	}

	if insecureRegistry {
		ctx.DockerDaemonInsecureSkipTLSVerify = true
		ctx.DockerInsecureSkipTLSVerify = types.NewOptionalBool(true)
	}

	if imageArchitecture != "" {
		ctx.ArchitectureChoice = imageArchitecture
	}

	return ctx
}

func readImageSource(ctx context.Context, sys *types.SystemContext, img string) (types.ImageSource, error) {
	ref, err := parseImageName(img)
	if err != nil {
		klog.Errorf("Could not parse image: %v", err)
		return nil, fmt.Errorf("Could not parse image: %w", err)
	}

	src, err := ref.NewImageSource(ctx, sys)
	if err != nil {
		klog.Errorf("Could not create image reference: %v", err)
		return nil, NewImagePullFailedError(err)
	}
	return src, nil
}

func parseImageName(img string) (types.ImageReference, error) {
	parts := strings.SplitN(img, ":", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf(`Invalid image name "%s", expected colon-separated transport:reference`, img)
	}
	switch parts[0] {
	case cdiv1.RegistrySchemeDocker:
		return docker.ParseReference(parts[1])
	case cdiv1.RegistrySchemeOci:
		return archive.ParseReference(parts[1])
	}
	return nil, fmt.Errorf(`Invalid image name "%s", unknown transport`, img)
}

func closeImage(c io.Closer) {
	if err := c.Close(); err != nil {
		klog.Warningf("Could not close image source: %v ", err)
	}
}

// copyImage extracts the image's disk image into destDir.
func (rd *RegistryDataSource) copyImage(destDir, pathPrefix string, preallocation bool) (*types.ImageInspectInfo, error) {
	klog.Infof("Downloading image from '%v', copying file from '%v' to '%v'", rd.endpoint, pathPrefix, destDir)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srcCtx := buildSourceContext(rd.accessKey, rd.secKey, rd.imageArchitecture, rd.certDir, rd.insecureTLS)

	src, err := readImageSource(ctx, srcCtx, rd.endpoint)
	if err != nil {
		return nil, err
	}
	defer closeImage(src)

	cache := blobinfocache.DefaultCache(srcCtx)
	openBlob := func(ctx context.Context, layer types.BlobInfo) (io.ReadCloser, error) {
		blob, _, err := src.GetBlob(ctx, layer, cache)
		return blob, err
	}

	writer := diskWriter{destDir: destDir, preallocation: preallocation}
	var disk layerDisk = containerDisk{disk: writer, pathPrefix: pathPrefix}
	if rd.layer != nil {
		disk = artifactDisk{disk: writer, pathPrefix: pathPrefix, selector: rd.layer}
	}

	candidates, info, err := disk.resolve(ctx, srcCtx, src)
	if err != nil {
		return nil, err
	}
	if err := extractDisk(ctx, disk, candidates, openBlob); err != nil {
		return nil, err
	}
	return info, nil
}

// GetImageDigest returns the digest of the container image at url.
// url: source registry url.
// accessKey: accessKey for the registry described in url.
// secKey: secretKey for the registry described in url.
// certDir: directory public CA keys are stored for registry identity verification
// insecureRegistry: boolean if true will allow insecure registries.
func GetImageDigest(url, accessKey, secKey, certDir string, insecureRegistry bool) (string, error) {
	klog.Infof("Inspecting image from '%v'", url)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srcCtx := buildSourceContext(accessKey, secKey, "", certDir, insecureRegistry)

	src, err := readImageSource(ctx, srcCtx, url)
	if err != nil {
		return "", err
	}
	defer closeImage(src)

	imageManifest, _, err := src.GetManifest(context.Background(), nil)
	if err != nil {
		return "", err
	}

	digest, err := manifest.Digest(imageManifest)
	if err != nil {
		return "", err
	}

	return digest.String(), nil
}
