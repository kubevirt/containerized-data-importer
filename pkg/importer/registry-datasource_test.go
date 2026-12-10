package importer

import (
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/containers/image/v5/types"

	cdiv1 "kubevirt.io/containerized-data-importer-api/pkg/apis/core/v1beta1"
	"kubevirt.io/containerized-data-importer/pkg/common"
)

var (
	imageFile = filepath.Join(imageDir, "registry-image.tar")
)

var _ = Describe("Registry trusted CA certificates", func() {
	It("collects the trusted CA bundle from the configured directory", func() {
		trustedDir := GinkgoT().TempDir()
		name := filepath.Base(trustedDir) + ".crt"
		data := []byte("configured trusted CA certificate")
		Expect(os.WriteFile(filepath.Join(trustedDir, name), data, 0600)).To(Succeed())
		GinkgoT().Setenv(common.ImporterTrustedCADirVar, trustedDir)

		allCerts, err := CreateCertificateDir("")
		Expect(err).NotTo(HaveOccurred())
		target := filepath.Join(allCerts, "trusted-ca-"+name)
		DeferCleanup(os.Remove, target)
		copied, err := os.ReadFile(target)
		Expect(err).NotTo(HaveOccurred())
		Expect(copied).To(Equal(data))
	})

	It("returns an error when the configured trusted CA directory is missing", func() {
		GinkgoT().Setenv(common.ImporterTrustedCADirVar, filepath.Join(GinkgoT().TempDir(), "missing"))
		_, err := CreateCertificateDir("")
		Expect(err).To(HaveOccurred())
		Expect(os.IsNotExist(err)).To(BeTrue())
	})
})

var _ = Describe("Registry data source", func() {
	var tmpDir string
	var err error
	var ds *RegistryDataSource

	BeforeEach(func() {
		tmpDir, err = os.MkdirTemp("", "scratch")
		Expect(err).NotTo(HaveOccurred())
		By("tmpDir: " + tmpDir)
	})

	AfterEach(func() {
		os.RemoveAll(tmpDir)
		if ds != nil {
			err = ds.Close()
			Expect(err).NotTo(HaveOccurred())
			ds = nil
		}
	})

	It("should return transfer after info is called", func() {
		ds, err = NewRegistryDataSource("", "", "", "", "", "", "", "", "", true)
		Expect(err).ToNot(HaveOccurred())
		result, err := ds.Info()
		Expect(err).NotTo(HaveOccurred())
		Expect(ProcessingPhaseTransferScratch).To(Equal(result))
	})

	DescribeTable("collectCerts preserves certificates with colliding normalized names", func(prefix string) {
		sourceDir := filepath.Join(tmpDir, "source")
		targetDir := filepath.Join(tmpDir, "target")
		Expect(os.Mkdir(sourceDir, 0700)).To(Succeed())
		Expect(os.Mkdir(targetDir, 0700)).To(Succeed())
		// Include a name that also collides with the first numeric suffix.
		names := []string{"bundle.crt", "bundle.pem", "bundle-1.crt"}
		for _, name := range names {
			Expect(os.WriteFile(filepath.Join(sourceDir, name), []byte(name), 0600)).To(Succeed())
		}

		Expect(collectCerts(sourceDir, targetDir, prefix)).To(Succeed())
		entries, err := os.ReadDir(targetDir)
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(HaveLen(len(names)))
		var contents []string
		for _, entry := range entries {
			Expect(entry.Name()).To(HavePrefix(prefix))
			Expect(filepath.Ext(entry.Name())).To(Equal(".crt"))
			data, err := os.ReadFile(filepath.Join(targetDir, entry.Name()))
			Expect(err).NotTo(HaveOccurred())
			contents = append(contents, string(data))
		}
		Expect(contents).To(ConsistOf(names))
	},
		Entry("for registry certificates", ""),
		Entry("for proxy certificates", "proxy-"),
		Entry("for trusted CA certificates", "trusted-ca-"),
	)

	DescribeTable("Transfer should", func(ep, accKey, secKey, certDir, scratchPath string, insecureRegistry bool, wantErr bool) {
		if scratchPath == "" {
			scratchPath = tmpDir
		}
		ds, err = NewRegistryDataSource(ep, accKey, secKey, "", "", certDir, "", "", "", insecureRegistry)
		Expect(err).ToNot(HaveOccurred())

		// Need to pass in a real path if we don't want scratch space needed error.
		result, err := ds.Transfer(scratchPath, false)
		if !wantErr {
			Expect(err).NotTo(HaveOccurred())
			Expect(ProcessingPhaseConvert).To(Equal(result))
			Expect(filepath.Join(scratchPath, containerDiskImageDir)).To(Equal(ds.imageDir))
		} else {
			Expect(err).To(HaveOccurred())
			Expect(ProcessingPhaseError).To(Equal(result))
		}
	},
		Entry("successfully return Convert on valid scratch space and empty user parameters", "oci-archive:"+imageFile, "", "", "", "", true, false),
		Entry("successfully return Convert on valid scratch space and parameters", "oci-archive:"+imageFile, "username", "password", "/path/to/cert", "", true, false),
		Entry("return Error on invalid scratch space", "oci-archive:"+imageFile, "", "", "", "/invalid", true, true),
		Entry("return Error on valid scratch space, but CopyImage failed", "invalid", "", "", "", "", true, true),
	)

	It("node pull Transfer should successfully return Convert when given valid args", func() {
		diskDir := filepath.Join(tmpDir, containerDiskImageDir)
		Expect(os.Mkdir(diskDir, 0755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(diskDir, "disk.img"), []byte("image"), 0600)).To(Succeed())
		ds, err = NewRegistryDataSource("", "", "", "", "", "", string(cdiv1.RegistryPullNode), tmpDir, "", true)
		Expect(err).ToNot(HaveOccurred())
		result, err := ds.Transfer(tmpDir, false)
		Expect(err).NotTo(HaveOccurred())
		Expect(ProcessingPhaseConvert).To(Equal(result))
		Expect(filepath.Join(tmpDir, containerDiskImageDir)).To(Equal(ds.imageDir))
	})

	It("TransferFile should not be called", func() {
		ds, err = NewRegistryDataSource("", "", "", "", "", "", "", "", "", true)
		Expect(err).ToNot(HaveOccurred())
		result, err := ds.TransferFile("file", false)
		Expect(err).To(HaveOccurred())
		Expect(ProcessingPhaseError).To(Equal(result))
	})

	DescribeTable("GetTerminationMessage should contain labels collected from the image", func(pullMethod string) {
		ds, err = NewRegistryDataSource("", "", "", "", "", "", pullMethod, "", "", true)
		Expect(err).ToNot(HaveOccurred())
		envVariables := []string{
			"INSTANCETYPE_KUBEVIRT_IO_DEFAULT_INSTANCETYPE=u1.small",
			"INSTANCETYPE_KUBEVIRT_IO_DEFAULT_PREFERENCE=fedora",
		}
		if pullMethod == string(cdiv1.RegistryPullNode) {
			envFile := filepath.Join(tmpDir, "env-file")
			envString := strings.Join(envVariables, "\n")
			err := os.WriteFile(envFile, []byte(envString), 0600)
			Expect(err).NotTo(HaveOccurred())
			ds.envFile = envFile
		} else {
			ds.info = &types.ImageInspectInfo{
				Env: envVariables,
			}
		}
		termMesg := ds.GetTerminationMessage()
		Expect(termMesg).ToNot(BeNil())
		Expect(termMesg.Labels).To(HaveLen(2))
		Expect(termMesg.Labels).To(HaveKeyWithValue("instancetype.kubevirt.io/default-instancetype", "u1.small"))
		Expect(termMesg.Labels).To(HaveKeyWithValue("instancetype.kubevirt.io/default-preference", "fedora"))
	},
		Entry("when pull method = pod", string(cdiv1.RegistryPullPod)),
		Entry("when pull method = node", string(cdiv1.RegistryPullNode)),
	)

	It("Transfer should return error for bootc image when pull method = pod", func() {
		ds, err = NewRegistryDataSource("oci-archive:"+filepath.Join(imageDir, "bootc-registry-image.tar"), "", "", "", "", "", "", "", "", true)
		Expect(err).ToNot(HaveOccurred())
		result, err := ds.Transfer(tmpDir, false)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("bootc image detected"))
		Expect(ProcessingPhaseError).To(Equal(result))
	})

	DescribeTable("Transfer should return error for bootc image when pull method = node and", func(dirName string) {
		err := os.Mkdir(filepath.Join(tmpDir, dirName), 0755)
		Expect(err).NotTo(HaveOccurred())
		ds, err = NewRegistryDataSource("", "", "", "", "", "", string(cdiv1.RegistryPullNode), tmpDir, "", true)
		Expect(err).NotTo(HaveOccurred())
		result, err := ds.Transfer(tmpDir, false)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("bootc image detected"))
		Expect(ProcessingPhaseError).To(Equal(result))
	},
		Entry("and ostree folder exists in ImageRootDir", "ostree"),
		Entry("and sysroot folder exists in ImageRootDir", "sysroot"),
	)

	It("Transfer should return error when imageRootDir is empty", func() {
		ds, err = NewRegistryDataSource("", "", "", "", "", "", string(cdiv1.RegistryPullNode), "", "", true)
		Expect(err).NotTo(HaveOccurred())
		result, err := ds.Transfer(tmpDir, false)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("ImporterImageRootDir environment variable is empty"))
		Expect(ProcessingPhaseError).To(Equal(result))
	})

	It("GetTerminationMessage should return nil when ImporterEnvFile is empty", func() {
		ds, err = NewRegistryDataSource("", "", "", "", "", "", string(cdiv1.RegistryPullNode), "", "", true)
		Expect(err).NotTo(HaveOccurred())
		termMesg := ds.GetTerminationMessage()
		Expect(termMesg).To(BeNil())
	})

	It("getImageFileName should return an error with non-existing image directory", func() {
		_, err := getImageFileName("/invalid")
		Expect(err).To(HaveOccurred())
		Expect("image directory does not exist").To(Equal(err.Error()))
	})

	It("getImageFileName should return an error with invalid image directory", func() {
		file, err := os.Create(filepath.Join(tmpDir, "test"))
		Expect(err).NotTo(HaveOccurred())
		_, err = getImageFileName(file.Name())
		Expect(err).To(HaveOccurred())
		Expect(strings.Contains(err.Error(), "image file does not exist in image directory")).To(BeTrue())
	})

	It("getImageFileName should return an error with empty image directory", func() {
		err := os.Mkdir(filepath.Join(tmpDir, containerDiskImageDir), os.ModeDir)
		Expect(err).NotTo(HaveOccurred())
		_, err = getImageFileName(filepath.Join(tmpDir, containerDiskImageDir))
		Expect(err).To(HaveOccurred())
		Expect("image file does not exist in image directory - directory is empty").To(Equal(err.Error()))
	})

	It("getImageFileName should return an error with image directory containing another directory", func() {
		err := os.Mkdir(filepath.Join(tmpDir, containerDiskImageDir), os.ModeDir)
		Expect(err).NotTo(HaveOccurred())
		err = os.Mkdir(filepath.Join(tmpDir, containerDiskImageDir, "anotherdir"), os.ModeDir)
		Expect(err).NotTo(HaveOccurred())
		_, err = getImageFileName(filepath.Join(tmpDir, containerDiskImageDir))
		Expect(err).To(HaveOccurred())
		Expect("image directory contains another directory").To(Equal(err.Error()))
	})

	It("getImageFileName should return an error with zero length filename", func() {
		err := os.Mkdir(filepath.Join(tmpDir, containerDiskImageDir), os.ModeDir)
		Expect(err).NotTo(HaveOccurred())
		_, err = os.Create(filepath.Join(tmpDir, containerDiskImageDir, " "))
		Expect(err).NotTo(HaveOccurred())
		_, err = getImageFileName(filepath.Join(tmpDir, containerDiskImageDir))
		Expect(err).To(HaveOccurred())
		Expect("image file does has no name").To(Equal(err.Error()))
	})

	It("getImageFileName should return an error with multiple files in the image directory", func() {
		err := os.Mkdir(filepath.Join(tmpDir, containerDiskImageDir), os.ModeDir)
		Expect(err).NotTo(HaveOccurred())
		_, err = os.Create(filepath.Join(tmpDir, containerDiskImageDir, "extra-file"))
		Expect(err).NotTo(HaveOccurred())
		_, err = os.Create(filepath.Join(tmpDir, containerDiskImageDir, "disk.img"))
		Expect(err).NotTo(HaveOccurred())
		_, err = getImageFileName(filepath.Join(tmpDir, containerDiskImageDir))
		Expect(err).To(HaveOccurred())
		Expect("image directory contains more than one file").To(Equal(err.Error()))
	})
})

var _ = Describe("Registry Importer", func() {
	source := "oci-archive:" + imageFile
	malformedSource := "oci-archive:" + filepath.Join(imageDir, "malformed-registry-image.tar")
	multiArchSource := "oci-archive:" + filepath.Join(imageDir, "multiarch-registry-image.tar")
	bootcSource := "oci-archive:" + filepath.Join(imageDir, "bootc-registry-image.tar")

	var tmpDir string
	var err error

	BeforeEach(func() {
		tmpDir, err = os.MkdirTemp("", "scratch")
		Expect(err).NotTo(HaveOccurred())
		By("tmpDir: " + tmpDir)
	})

	AfterEach(func() {
		os.RemoveAll(tmpDir)
	})

	DescribeTable("Should extract a single file", func(source string) {
		info, err := (&RegistryDataSource{endpoint: source}).copyImage(tmpDir, "disk/cirros-0.3.4-x86_64-disk.img", false)
		Expect(err).ToNot(HaveOccurred())
		Expect(info).ToNot(BeNil())

		file := filepath.Join(tmpDir, "disk/cirros-0.3.4-x86_64-disk.img")
		Expect(file).To(BeARegularFile())
	},
		Entry("when all image layers are valid", source),
		Entry("when one of the image layers is malformed", malformedSource),
	)
	It("Should return an error if a single file is not found", func() {
		info, err := (&RegistryDataSource{endpoint: source}).copyImage(tmpDir, "disk/invalid.img", false)
		Expect(err).To(HaveOccurred())
		Expect(info).To(BeNil())

		file := filepath.Join(tmpDir, "disk/cirros-0.3.4-x86_64-disk.img")
		_, err = os.Stat(file)
		Expect(err).To(HaveOccurred())
	})
	DescribeTable("Should correctly assert image architecture", func(source string, architecture string, wantErr bool) {
		info, err := (&RegistryDataSource{endpoint: source, imageArchitecture: architecture}).copyImage(tmpDir, "disk/", false)
		if wantErr {
			Expect(err).To(HaveOccurred())
			Expect(info).To(BeNil())
		} else {
			Expect(err).ToNot(HaveOccurred())
			Expect(info).ToNot(BeNil())
		}
	},
		Entry("when archive is a image and architecture doesn't match specified architecture", source, "arm64", true),
		Entry("when archive is a image and architecture matches specified arechitecture", source, "amd64", false),
		Entry("when archive is an image index and architecture doesn't match specified architecture", multiArchSource, "invalid", true),
		Entry("when archive is an image index and architecture matches specified architecture", multiArchSource, "amd64", false),
	)

	It("Should detect a bootc image and return ErrBootcImageDetected", func() {
		info, err := (&RegistryDataSource{endpoint: bootcSource}).copyImage(tmpDir, "disk/", false)
		Expect(err).To(HaveOccurred())
		Expect(err).To(MatchError(ErrBootcImageDetected))
		Expect(info).To(BeNil())
	})

	It("Should not detect a non-bootc image as bootc", func() {
		info, err := (&RegistryDataSource{endpoint: source}).copyImage(tmpDir, "disk/cirros-0.3.4-x86_64-disk.img", false)
		Expect(err).ToNot(HaveOccurred())
		Expect(info).ToNot(BeNil())
	})
})

var _ = Describe("Layer selector parsing", func() {
	DescribeTable("should select no layer", func(matchAnnotationsJSON string) {
		Expect(parseLayerSelector(matchAnnotationsJSON)).To(BeNil())
	},
		Entry("when the importer pod receives no annotations", ""),
		Entry("when the annotations are empty", "{}"),
		Entry("when the annotations are null", "null"),
	)

	It("should select the layer by every annotation", func() {
		selector, err := parseLayerSelector(`{"org.example.disk.name":"rootdisk","org.example.disk.size":"10Gi"}`)
		Expect(err).ToNot(HaveOccurred())
		Expect(selector).To(Equal(&cdiv1.LayerSelector{MatchAnnotations: map[string]string{
			"org.example.disk.name": "rootdisk",
			"org.example.disk.size": "10Gi",
		}}))
	})

	DescribeTable("should refuse annotations that are not a string map", func(matchAnnotationsJSON string) {
		_, err := parseLayerSelector(matchAnnotationsJSON)
		Expect(err).To(MatchError(ContainSubstring("invalid layer match annotations")))
	},
		Entry("when the JSON is malformed", `{"org.example.disk.name":`),
		Entry("when an annotation value is not a string", `{"org.example.disk.name":1}`),
		Entry("when the annotations are a list", `["rootdisk"]`),
	)
})
