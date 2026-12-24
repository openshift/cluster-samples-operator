package stub

import (
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	configv1 "github.com/openshift/api/config/v1"
	imagev1 "github.com/openshift/api/image/v1"
	v1 "github.com/openshift/api/samples/v1"
)

func TestImageStreamImportMode(t *testing.T) {
	tests := []struct {
		name          string
		image         *configv1.Image
		getErr        error
		expected      configv1.ImportModeType
		wantErr       bool
		wantErrIsSent bool
	}{
		{
			name: "preserve original is accepted",
			image: &configv1.Image{Status: configv1.ImageStatus{
				ImageStreamImportMode: configv1.ImportModePreserveOriginal,
			}},
			expected: configv1.ImportModePreserveOriginal,
		},
		{
			name: "legacy is accepted",
			image: &configv1.Image{Status: configv1.ImageStatus{
				ImageStreamImportMode: configv1.ImportModeLegacy,
			}},
			expected: configv1.ImportModeLegacy,
		},
		{
			name:          "empty status is retryable",
			image:         &configv1.Image{},
			wantErr:       true,
			wantErrIsSent: true,
		},
		{
			name: "invalid status is retryable",
			image: &configv1.Image{Status: configv1.ImageStatus{
				ImageStreamImportMode: configv1.ImportModeType("invalid"),
			}},
			wantErr:       true,
			wantErrIsSent: true,
		},
		{
			name:          "missing image config is retryable",
			getErr:        kerrors.NewNotFound(schema.GroupResource{Group: "config.openshift.io", Resource: "images"}, "cluster"),
			wantErr:       true,
			wantErrIsSent: true,
		},
		{
			name:    "image config lookup errors are returned",
			getErr:  errors.New("lookup failed"),
			wantErr: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			h, _, _ := setup()
			originalGetImageConfig := getImageConfig
			t.Cleanup(func() {
				getImageConfig = originalGetImageConfig
			})
			image := test.image
			getImageConfig = func(h *Handler) (*configv1.Image, error) {
				return image, test.getErr
			}
			got, err := h.imageStreamImportMode()
			if test.wantErr {
				if test.wantErrIsSent {
					if !errors.Is(err, errImageStreamImportModeUnavailable) {
						t.Fatalf("expected unavailable import mode error, got %v", err)
					}
				} else if err != test.getErr {
					t.Fatalf("expected image config lookup error %v, got %v", test.getErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != test.expected {
				t.Fatalf("got import mode %q, want %q", got, test.expected)
			}
		})
	}
}

func TestUpsertImageStreamAppliesImportModeAndPreservesEOLTags(t *testing.T) {
	h, cfg, _ := setup()
	originalGetImageConfig := getImageConfig
	t.Cleanup(func() {
		getImageConfig = originalGetImageConfig
	})
	payload := testImageStream("stream", "latest")
	existing := testImageStream("stream", "latest")
	existing.ResourceVersion = "12"
	existing.Spec.Tags[0].ImportPolicy.ImportMode = imagev1.ImportModeLegacy
	existing.Spec.Tags = append(existing.Spec.Tags, imagev1.TagReference{
		Name: "eol",
		From: &corev1.ObjectReference{Kind: "DockerImage", Name: "registry/image:eol"},
		ImportPolicy: imagev1.TagImportPolicy{
			ImportMode: imagev1.ImportModeLegacy,
		},
	})

	err := h.upsertImageStream(payload, existing, cfg, configv1.ImportModePreserveOriginal)
	if err != nil {
		t.Fatal(err)
	}

	fakeClient := h.imageclientwrapper.(*fakeImageStreamClientWrapper)
	updated := fakeClient.streams["stream"]
	if updated.Spec.Tags[0].ImportPolicy.ImportMode != imagev1.ImportModePreserveOriginal {
		t.Fatalf("payload tag import mode = %q, want PreserveOriginal", updated.Spec.Tags[0].ImportPolicy.ImportMode)
	}
	if updated.Spec.Tags[1].Name != "eol" {
		t.Fatalf("EOL tag was not preserved: %#v", updated.Spec.Tags)
	}
	if updated.Spec.Tags[1].ImportPolicy.ImportMode != imagev1.ImportModeLegacy {
		t.Fatalf("EOL tag import mode = %q, want Legacy", updated.Spec.Tags[1].ImportPolicy.ImportMode)
	}
}

func TestCreateSamplesReconcilesImportModeDrift(t *testing.T) {
	h, cfg, _ := setup()
	payload := testImageStream("stream", "latest")
	existing := testImageStream("stream", "latest")
	existing.ResourceVersion = "7"
	existing.Spec.Tags[0].ImportPolicy.ImportMode = imagev1.ImportModeLegacy

	fakeGetter := h.Fileimagegetter.(*fakeImageStreamFromFileGetter)
	fakeGetter.streams["payload"] = payload
	h.imagestreamFile["stream"] = "payload"
	fakeClient := h.imageclientwrapper.(*fakeImageStreamClientWrapper)
	fakeClient.streams["stream"] = existing

	_, err := h.createSamples(cfg, false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	updated := fakeClient.streams["stream"]
	if updated.Spec.Tags[0].ImportPolicy.ImportMode != imagev1.ImportModeLegacy {
		t.Fatalf("existing stream import mode = %q, want Legacy", updated.Spec.Tags[0].ImportPolicy.ImportMode)
	}

	getImageConfig = func(h *Handler) (*configv1.Image, error) {
		return &configv1.Image{Status: configv1.ImageStatus{
			ImageStreamImportMode: configv1.ImportModePreserveOriginal,
		}}, nil
	}
	_, err = h.createSamples(cfg, false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	updated = fakeClient.streams["stream"]
	if updated.Spec.Tags[0].ImportPolicy.ImportMode != imagev1.ImportModePreserveOriginal {
		t.Fatalf("drift was not reconciled; import mode = %q", updated.Spec.Tags[0].ImportPolicy.ImportMode)
	}
}

func TestImportTagPreservesTagImportMode(t *testing.T) {
	stream := testImageStream("stream", "1")
	stream.Spec.Tags[0].ImportPolicy.ImportMode = imagev1.ImportModeLegacy
	stream.Spec.Tags = append(stream.Spec.Tags, imagev1.TagReference{
		Name: "eol",
		From: &corev1.ObjectReference{Kind: "DockerImage", Name: "registry/image:eol"},
		ImportPolicy: imagev1.TagImportPolicy{
			ImportMode: imagev1.ImportModePreserveOriginal,
		},
	})

	legacyImport, err := importTag(stream, "1")
	if err != nil {
		t.Fatal(err)
	}
	if legacyImport.Spec.Images[0].ImportPolicy.ImportMode != imagev1.ImportModeLegacy {
		t.Fatalf("retry import mode = %q, want Legacy", legacyImport.Spec.Images[0].ImportPolicy.ImportMode)
	}

	preserveOriginalImport, err := importTag(stream, "eol")
	if err != nil {
		t.Fatal(err)
	}
	if preserveOriginalImport.Spec.Images[0].ImportPolicy.ImportMode != imagev1.ImportModePreserveOriginal {
		t.Fatalf("retry import mode = %q, want PreserveOriginal", preserveOriginalImport.Spec.Images[0].ImportPolicy.ImportMode)
	}
}

func testImageStream(name, tag string) *imagev1.ImageStream {
	return &imagev1.ImageStream{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: v1.OperatorNamespace,
			Labels:    map[string]string{},
		},
		Spec: imagev1.ImageStreamSpec{
			Tags: []imagev1.TagReference{{
				Name: tag,
				From: &corev1.ObjectReference{
					Kind: "DockerImage",
					Name: "registry/image:" + tag,
				},
			}},
		},
	}
}
