package manifest

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestA11yMergeFeatureNone(t *testing.T) {
	a := A11y{Features: []A11yFeature{A11yFeatureNone}}
	a.Merge(&A11y{AccessModes: []A11yAccessMode{A11yAccessModeTextual}})
	assert.Equal(t, []A11yFeature{A11yFeatureNone}, a.Features)

	a.Merge(&A11y{Features: []A11yFeature{A11yFeatureTableOfContents}})
	assert.Equal(t, []A11yFeature{A11yFeatureTableOfContents}, a.Features)

	a.Merge(&A11y{Features: []A11yFeature{A11yFeatureNone}})
	assert.Equal(t, []A11yFeature{A11yFeatureTableOfContents}, a.Features)
}

func TestA11yUnmarshalMinimalJSON(t *testing.T) {
	var m A11y
	require.NoError(t, json.Unmarshal([]byte("{}"), &m))
	assert.Equal(t, NewA11y(), m, "unmarshalled JSON object should be equal to A11y object")
}

func TestA11yUnmarshalFullJSON(t *testing.T) {
	var m A11y
	require.NoError(t, json.Unmarshal([]byte(`{
		"conformsTo": ["https://profile1", "https://profile2"],
		"certification": {
			"certifiedBy": "company1",
			"credential": "credential1",
			"report": "https://report1"
		},
		"summary": "Summary",
		"accessMode": ["auditory", "chartOnVisual"],
		"accessModeSufficient": [["visual", "tactile"]],
		"feature": ["readingOrder", "alternativeText"],
		"hazard": ["flashing", "motionSimulation"],
		"exemption": ["eaa-fundamental-alteration", "eaa-microenterprise"]
	}`), &m))
	assert.Equal(t, A11y{
		ConformsTo: []A11yProfile{
			"https://profile1",
			"https://profile2",
		},
		Certification: &A11yCertification{
			CertifiedBy: "company1",
			Credential:  "credential1",
			Report:      "https://report1",
		},
		Summary: "Summary",
		AccessModes: []A11yAccessMode{
			A11yAccessModeAuditory,
			A11yAccessModeChartOnVisual,
		},
		AccessModesSufficient: A11yPrimaryAccessModeLists{
			{
				A11yPrimaryAccessModeVisual,
				A11yPrimaryAccessModeTactile,
			},
		},
		Features: []A11yFeature{
			A11yFeatureReadingOrder,
			A11yFeatureAlternativeText,
		},
		Hazards: []A11yHazard{
			A11yHazardFlashing,
			A11yHazardMotionSimulation,
		},
		Exemptions: []A11yExemption{
			A11yExemptionEAAFundamentalAlteration,
			A11yExemptionEAAMicroenterprise,
		},
	}, m, "unmarshalled JSON object should be equal to A11y object")
}

func TestA11yUnmarshalInvalidSummaryIsIgnored(t *testing.T) {
	var m A11y
	require.NoError(t, json.Unmarshal([]byte(`{"summary": ["sum1", "sum2"]}`), &m))
	assert.Equal(t, NewA11y(), m, "unmarshalled JSON object should be equal to A11y object")
}

func TestA11yUnmarshalConformsToString(t *testing.T) {
	var m A11y
	require.NoError(t, json.Unmarshal([]byte(`{"conformsTo": "http://www.idpf.org/epub/a11y/accessibility-20170105.html#wcag-a"}`), &m))
	var e A11y = NewA11y()
	e.ConformsTo = []A11yProfile{EPUBA11y10WCAG20A}
	assert.Equal(t, e, m, "unmarshalled JSON object should be equal to A11y object")
}

func TestA11yUnmarshalConformsToArray(t *testing.T) {
	var m A11y
	require.NoError(t, json.Unmarshal([]byte(`{"conformsTo": ["http://www.idpf.org/epub/a11y/accessibility-20170105.html#wcag-a", "https://profile2"]}`), &m))
	var e A11y = NewA11y()
	e.ConformsTo = []A11yProfile{EPUBA11y10WCAG20A, "https://profile2"}
	assert.Equal(t, e, m, "unmarshalled JSON object should be equal to A11y object")
}

func TestA11ySortConformsTo(t *testing.T) {
	a := A11yProfileList{
		EPUBA11y10WCAG20A,
		EPUBA11y11WCAG22A,
		EPUBA11y11WCAG20AA,
		EPUBA11y11WCAG21AA,
		EPUBA11y11WCAG22AAA,
	}
	a.Sort()
	assert.Equal(t, A11yProfileList{
		EPUBA11y11WCAG22AAA,
		EPUBA11y11WCAG22A,
		EPUBA11y11WCAG21AA,
		EPUBA11y11WCAG20AA,
		EPUBA11y10WCAG20A,
	}, a)
}

func TestA11yUnmarshalAccessModeSufficientContainingBothStringsAndArrays(t *testing.T) {
	var m A11y
	require.NoError(t, json.Unmarshal([]byte(`{"accessModeSufficient": ["auditory", ["visual", "tactile"], [], "visual"]}`), &m))
	var e A11y = NewA11y()
	e.AccessModesSufficient = A11yPrimaryAccessModeLists{
		{A11yPrimaryAccessModeAuditory},
		{A11yPrimaryAccessModeVisual, A11yPrimaryAccessModeTactile},
		{A11yPrimaryAccessModeVisual},
	}
	assert.Equal(t, e, m, "unmarshalled JSON object should be equal to A11y object")
}

func TestA11yMarshalMinimalJSON(t *testing.T) {
	m := A11y{
		ConformsTo:            []A11yProfile{},
		AccessModes:           []A11yAccessMode{},
		AccessModesSufficient: A11yPrimaryAccessModeLists{},
		Features:              []A11yFeature{},
		Hazards:               []A11yHazard{},
		Exemptions:            []A11yExemption{},
	}
	data, err := json.Marshal(m)
	require.NoError(t, err)
	assert.Equal(t, data, []byte(`{}`), "unmarshalled JSON object should be equal to A11y object")
}

func TestA11yMarshalFullJSON(t *testing.T) {
	m := A11y{
		ConformsTo: []A11yProfile{
			"http://www.idpf.org/epub/a11y/accessibility-20170105.html#wcag-a",
			"https://profile2",
		},
		Certification: &A11yCertification{
			CertifiedBy: "company1",
			Credential:  "credential1",
			Report:      "https://report1",
		},
		Summary: "Summary",
		AccessModes: []A11yAccessMode{
			A11yAccessModeAuditory,
			A11yAccessModeChartOnVisual,
		},
		AccessModesSufficient: A11yPrimaryAccessModeLists{
			{A11yPrimaryAccessModeAuditory},
			{
				A11yPrimaryAccessModeVisual,
				A11yPrimaryAccessModeTactile,
			},
			{A11yPrimaryAccessModeVisual},
		},
		Features: []A11yFeature{
			A11yFeatureReadingOrder,
			A11yFeatureAlternativeText,
		},
		Hazards: []A11yHazard{
			A11yHazardFlashing,
			A11yHazardMotionSimulation,
		},
		Exemptions: []A11yExemption{
			A11yExemptionEAAFundamentalAlteration,
			A11yExemptionEAAMicroenterprise,
		},
	}
	data, err := json.Marshal(m)
	require.NoError(t, err)
	assert.Equal(
		t,
		data,
		[]byte(`{"conformsTo":["http://www.idpf.org/epub/a11y/accessibility-20170105.html#wcag-a","https://profile2"],"certification":{"certifiedBy":"company1","credential":"credential1","report":"https://report1"},"summary":"Summary","accessMode":["auditory","chartOnVisual"],"accessModeSufficient":[["auditory"],["visual","tactile"],["visual"]],"feature":["readingOrder","alternativeText"],"hazard":["flashing","motionSimulation"],"exemption":["eaa-fundamental-alteration","eaa-microenterprise"]}`),
	)
}

func TestA11yMarshalConformsToSingleValue(t *testing.T) {
	m := A11y{
		ConformsTo: []A11yProfile{
			EPUBA11y11WCAG22AA,
		},
	}
	data, err := json.Marshal(m)
	require.NoError(t, err)
	assert.Equal(
		t,
		[]byte(`{"conformsTo":"https://www.w3.org/TR/epub-a11y-11#wcag-2.2-aa"}`),
		data,
	)
}

func TestA11yMarshalAccessModeSufficientSingleValue(t *testing.T) {
	m := A11y{
		AccessModesSufficient: A11yPrimaryAccessModeLists{
			{A11yPrimaryAccessModeTextual},
		},
	}
	data, err := json.Marshal(m)
	require.NoError(t, err)
	assert.Equal(
		t,
		[]byte(`{"accessModeSufficient":"textual"}`),
		data,
	)
}
