// Copyright 2026 Alexandre Mahdhaoui
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package managercontroller_test

import (
	"errors"
	"fmt"
	"testing"

	tfjson "github.com/hashicorp/terraform-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/managercontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/managercontrollermock"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

const (
	theModuleDir = "terraform/home-record"

	reportsChanges = true
	reportsNone    = false
)

func terraformRealizer(t *testing.T) (managercontroller.TerraformRealizer, *managercontrollermock.MockTerraform) {
	t.Helper()

	terraform := managercontrollermock.NewMockTerraform(t)

	return managercontroller.NewTerraformRealizer(t.Context(), terraform), terraform
}

func rootModule() citypes.Resource {
	return citypes.Resource{
		Kind: managercontroller.KindRootModule,
		Name: "home-record",
		Spec: map[string]any{"dir": theModuleDir},
	}
}

func planOf(actions ...tfjson.Actions) *tfjson.Plan {
	changes := make([]*tfjson.Change, 0, len(actions))
	for _, action := range actions {
		changes = append(changes, &tfjson.Change{Actions: action})
	}

	return planOfChanges(changes...)
}

func addressOf(index int) string {
	return fmt.Sprintf("aws_route53_record.home%d", index)
}

const countedNote = ", counted one per planned change where terraform's own summary counts a replace as two"

func appliedText(changes int) string {
	return fmt.Sprintf(
		"applied %d planned changes to the root module at %s%s", changes, theModuleDir, countedNote)
}

func wouldApplyText(changes int) string {
	return fmt.Sprintf(
		"would apply %d planned changes to the root module at %s%s", changes, theModuleDir, countedNote)
}

func planOfChanges(changes ...*tfjson.Change) *tfjson.Plan {
	plan := &tfjson.Plan{}
	for index, change := range changes {
		plan.ResourceChanges = append(plan.ResourceChanges, &tfjson.ResourceChange{
			Address: addressOf(index),
			Change:  change,
		})
	}

	return plan
}

func TestTheTerraformRealizerNamesItselfTerraform(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "terraform", managercontroller.NewTerraformRealizer(t.Context(), nil).Kind())
}

func TestTheTerraformRealizerRefusesAKindItDoesNotKnowByName(t *testing.T) {
	t.Parallel()

	r := managercontroller.NewTerraformRealizer(t.Context(), nil)

	_, err := r.Realize(citypes.Resource{Kind: "state-file", Name: "home"}, plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `cannot realize kind "state-file"`)
	assert.Contains(t, err.Error(), managercontroller.KindRootModule)
}

func TestTheTerraformRealizerRefusesARootModuleThatNamesNoDirectory(t *testing.T) {
	t.Parallel()

	r := managercontroller.NewTerraformRealizer(t.Context(), nil)

	_, err := r.Realize(citypes.Resource{Kind: managercontroller.KindRootModule, Name: "home"}, plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "spec.dir is required")
}

func TestTheTerraformRealizerRefusesADirectoryThatIsNotAString(t *testing.T) {
	t.Parallel()

	r := managercontroller.NewTerraformRealizer(t.Context(), nil)

	_, err := r.Realize(citypes.Resource{
		Kind: managercontroller.KindRootModule,
		Name: "home",
		Spec: map[string]any{"dir": 7},
	}, plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reading spec.dir")
	assert.Contains(t, err.Error(), "a string is required")
}

func TestTheTerraformRealizerRefusesToWorkWithNoTerraformBehindIt(t *testing.T) {
	t.Parallel()

	r := managercontroller.NewTerraformRealizer(t.Context(), nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "initializing the root module at "+theModuleDir)
	assert.Contains(t, err.Error(), "carries no terraform yet")
}

func TestTheTerraformRealizerKeepsARootModuleWhosePlanReportsNoChangeAtAll(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone, &tfjson.Plan{}, nil)

	action, err := r.Realize(rootModule(), plain)
	require.NoError(t, err)
	assert.Equal(t, "kept the root module at "+theModuleDir, action.Text)
	assert.False(t, action.Changed)
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerKeepsARootModuleWhosePlanHoldsOnlyNoOpChanges(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone,
		planOf(tfjson.Actions{tfjson.ActionNoop}, tfjson.Actions{tfjson.ActionNoop}), nil)

	action, err := r.Realize(rootModule(), plain)
	require.NoError(t, err)
	assert.Equal(t, "kept the root module at "+theModuleDir, action.Text)
	assert.False(t, action.Changed)
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerAppliesARootModuleWhosePlanHoldsARealChange(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges,
		planOf(tfjson.Actions{tfjson.ActionNoop}, tfjson.Actions{tfjson.ActionUpdate}), nil)
	terraform.EXPECT().Apply(mock.Anything, theModuleDir).Return(nil)

	action, err := r.Realize(rootModule(), plain)
	require.NoError(t, err)
	assert.Equal(t, appliedText(1), action.Text)
	assert.True(t, action.Changed)
}

func TestTheTerraformRealizerAppliesAResourceTerraformWillReplace(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges,
		planOf(tfjson.Actions{tfjson.ActionDelete, tfjson.ActionCreate}), nil)
	terraform.EXPECT().Apply(mock.Anything, theModuleDir).Return(nil)

	action, err := r.Realize(rootModule(), plain)
	require.NoError(t, err)
	assert.Equal(t, appliedText(1), action.Text)
	assert.True(t, action.Changed)
}

func TestTheTerraformRealizerAppliesAResourceTerraformWillDestroy(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges,
		planOf(tfjson.Actions{tfjson.ActionDelete}), nil)
	terraform.EXPECT().Apply(mock.Anything, theModuleDir).Return(nil)

	action, err := r.Realize(rootModule(), plain)
	require.NoError(t, err)
	assert.Equal(t, appliedText(1), action.Text)
	assert.True(t, action.Changed)
}

func TestTheTerraformRealizerAppliesAResourceTerraformWillForget(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges,
		planOf(tfjson.Actions{tfjson.ActionForget}), nil)
	terraform.EXPECT().Apply(mock.Anything, theModuleDir).Return(nil)

	action, err := r.Realize(rootModule(), plain)
	require.NoError(t, err)
	assert.Equal(t, appliedText(1), action.Text)
	assert.True(t, action.Changed)
}

func TestTheTerraformRealizerAppliesAnImportOfAResourceThatAlreadyMatchesTheModule(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges, planOfChanges(&tfjson.Change{
		Actions:   tfjson.Actions{tfjson.ActionNoop},
		Importing: &tfjson.Importing{ID: "Z1234/home.songe.example/A"},
	}), nil)
	terraform.EXPECT().Apply(mock.Anything, theModuleDir).Return(nil)

	action, err := r.Realize(rootModule(), plain)
	require.NoError(t, err)
	assert.Equal(t, appliedText(1), action.Text)
	assert.True(t, action.Changed)
}

func TestTheTerraformRealizerAppliesAPlanThatOnlyReadsADataSource(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges,
		planOf(tfjson.Actions{tfjson.ActionRead}, tfjson.Actions{tfjson.ActionNoop}), nil)
	terraform.EXPECT().Apply(mock.Anything, theModuleDir).Return(nil)

	action, err := r.Realize(rootModule(), plain)
	require.NoError(t, err)
	assert.Equal(t, appliedText(1), action.Text)
	assert.True(t, action.Changed)
}

func TestTheTerraformRealizerRefusesAPlanWhoseExitCodeSaysThereIsWorkAndWhoseDocumentHoldsNone(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges,
		planOf(tfjson.Actions{tfjson.ActionNoop}, tfjson.Actions{tfjson.ActionNoop}), nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "planning the root module at "+theModuleDir)
	assert.Contains(t, err.Error(), "terraform reported changes and the plan document counts 0")
	assert.Contains(t, err.Error(), "naming no-op")
	assert.Contains(t, err.Error(), "refuses a plan its two answers do not agree on")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerRefusesAPlanWhoseDocumentHoldsWorkAndWhoseExitCodeSaysThereIsNone(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone,
		planOf(tfjson.Actions{tfjson.ActionCreate}), nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "planning the root module at "+theModuleDir)
	assert.Contains(t, err.Error(), "terraform reported no changes and the plan document counts 1")
	assert.Contains(t, err.Error(), "naming create")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestARefusedPlanNamesTheImportItSawAlongsideTheAction(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone, planOfChanges(&tfjson.Change{
		Actions:   tfjson.Actions{tfjson.ActionNoop},
		Importing: &tfjson.Importing{ID: "Z1234/home.songe.example/A"},
	}), nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "naming no-op+import")
}

func TestARefusedPlanHoldingNoChangeAtAllSaysSo(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges, &tfjson.Plan{}, nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "naming no change at all")
}

func TestTheTerraformRealizerRefusesAnActionItDoesNotKnowByName(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges,
		planOf(tfjson.Actions{tfjson.Action("move")}), nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "planning the root module at "+theModuleDir)
	assert.Contains(t, err.Error(), `terraform answered actions this manager does not know`)
	assert.Contains(t, err.Error(), addressOf(0)+` holds "move"`)
	assert.Contains(t, err.Error(), "it knows no-op, create, read, update, delete, forget")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerRefusesAChangeCarryingAnEmptyActionList(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges,
		planOf(tfjson.Actions{}), nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), addressOf(0)+" holds an empty action list")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestARefusalNamesEveryAddressWhoseChangeTheManagerCouldNotRead(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges,
		planOf(tfjson.Actions{tfjson.Action("move")}, tfjson.Actions{}), nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), addressOf(0)+` holds "move"`)
	assert.Contains(t, err.Error(), addressOf(1)+" holds an empty action list")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerNamesAChangeTerraformGaveNoAddressFor(t *testing.T) {
	r, terraform := terraformRealizer(t)
	plan := &tfjson.Plan{ResourceChanges: []*tfjson.ResourceChange{
		{Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.Action("move")}}},
	}}
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges, plan, nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `a change terraform gave no address holds "move"`)
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerRefusesAResourceCarryingNoChangeBlock(t *testing.T) {
	r, terraform := terraformRealizer(t)

	var noChange *tfjson.Change

	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone, planOfChanges(noChange), nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "planning the root module at "+theModuleDir)
	assert.Contains(t, err.Error(), addressOf(0)+" holds no change block")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerRefusesAnOutputCarryingNoChangeBlock(t *testing.T) {
	r, terraform := terraformRealizer(t)
	plan := &tfjson.Plan{OutputChanges: map[string]*tfjson.Change{"address": nil}}
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone, plan, nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "output address holds no change block")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerNamesAnOutputTerraformGaveNoNameFor(t *testing.T) {
	r, terraform := terraformRealizer(t)
	plan := &tfjson.Plan{OutputChanges: map[string]*tfjson.Change{"": nil}}
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone, plan, nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "an output terraform gave no name holds no change block")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestARefusedPlanNamesTheActionCarriedByAnOutputChange(t *testing.T) {
	r, terraform := terraformRealizer(t)
	plan := &tfjson.Plan{OutputChanges: map[string]*tfjson.Change{
		"address": {Actions: tfjson.Actions{tfjson.ActionUpdate}},
	}}
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone, plan, nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "terraform reported no changes and the plan document counts 1")
	assert.Contains(t, err.Error(), "naming update")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerRefusesAResourceEntryTerraformLeftEmpty(t *testing.T) {
	r, terraform := terraformRealizer(t)
	plan := &tfjson.Plan{ResourceChanges: []*tfjson.ResourceChange{nil}}
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone, plan, nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "a change terraform gave no address holds no change block")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestForceStillRefusesAResourceCarryingNoChangeBlock(t *testing.T) {
	r, terraform := terraformRealizer(t)

	var noChange *tfjson.Change

	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone, planOfChanges(noChange), nil)

	_, err := r.Realize(rootModule(), managercontroller.Options{Force: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), addressOf(0)+" holds no change block")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerRefusesAnUnknownActionOnAnOutputByName(t *testing.T) {
	r, terraform := terraformRealizer(t)
	plan := &tfjson.Plan{OutputChanges: map[string]*tfjson.Change{
		"address": {Actions: tfjson.Actions{tfjson.Action("rename")}},
	}}
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges, plan, nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `output address holds "rename"`)
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestAnUnknownActionIsRefusedBeforeTheTwoAnswersAreCompared(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone,
		planOf(tfjson.Actions{tfjson.Action("move")}), nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not know")
	assert.NotContains(t, err.Error(), "do not agree")
}

func TestForceStillRefusesAnActionTheManagerDoesNotKnow(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone,
		planOf(tfjson.Actions{}), nil)

	_, err := r.Realize(rootModule(), managercontroller.Options{Force: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not know")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerRefusesAPlanTerraformCouldNotComplete(t *testing.T) {
	r, terraform := terraformRealizer(t)
	incomplete := false
	plan := planOf(tfjson.Actions{tfjson.ActionNoop})
	plan.Complete = &incomplete
	plan.DeferredChanges = []*tfjson.DeferredResourceChange{
		{Reason: "provider_config_unknown"},
		{Reason: "resource_config_unknown"},
	}
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges, plan, nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "planning the root module at "+theModuleDir)
	assert.Contains(t, err.Error(), "incomplete plan holding 2 deferred changes")
	assert.Contains(t, err.Error(), "naming provider_config_unknown and resource_config_unknown")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestARefusedIncompletePlanNamesADeferredChangeThatCarriesNoReason(t *testing.T) {
	r, terraform := terraformRealizer(t)
	incomplete := false
	plan := planOf(tfjson.Actions{tfjson.ActionNoop})
	plan.Complete = &incomplete
	plan.DeferredChanges = []*tfjson.DeferredResourceChange{{}}
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges, plan, nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "incomplete plan holding 1 deferred changes")
	assert.Contains(t, err.Error(), "naming an unnamed reason")
}

func TestAnIncompletePlanIsRefusedBeforeTheTwoAnswersAreCompared(t *testing.T) {
	r, terraform := terraformRealizer(t)
	incomplete := false
	plan := planOf(tfjson.Actions{tfjson.ActionCreate})
	plan.Complete = &incomplete
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone, plan, nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "incomplete plan holding 0 deferred changes, naming no reason")
	assert.NotContains(t, err.Error(), "do not agree")
}

func TestAnIncompletePlanIsRefusedBeforeAnUnreadableChangeIsNamed(t *testing.T) {
	r, terraform := terraformRealizer(t)

	var noChange *tfjson.Change

	incomplete := false
	plan := planOfChanges(noChange)
	plan.Complete = &incomplete
	plan.DeferredChanges = []*tfjson.DeferredResourceChange{{Reason: "provider_config_unknown"}}
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone, plan, nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "incomplete plan holding 1 deferred changes")
	assert.Contains(t, err.Error(), "naming provider_config_unknown")
	assert.NotContains(t, err.Error(), "holds no change block")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerReadsAPlanTerraformCompleted(t *testing.T) {
	r, terraform := terraformRealizer(t)
	complete := true
	plan := planOf(tfjson.Actions{tfjson.ActionCreate})
	plan.Complete = &complete
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges, plan, nil)
	terraform.EXPECT().Apply(mock.Anything, theModuleDir).Return(nil)

	action, err := r.Realize(rootModule(), plain)
	require.NoError(t, err)
	assert.True(t, action.Changed)
}

func TestTheTerraformRealizerCountsAnOutputChangeAsARealChange(t *testing.T) {
	r, terraform := terraformRealizer(t)
	plan := &tfjson.Plan{OutputChanges: map[string]*tfjson.Change{
		"address": {Actions: tfjson.Actions{tfjson.ActionUpdate}},
		"zone":    {Actions: tfjson.Actions{tfjson.ActionNoop}},
	}}
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges, plan, nil)
	terraform.EXPECT().Apply(mock.Anything, theModuleDir).Return(nil)

	action, err := r.Realize(rootModule(), plain)
	require.NoError(t, err)
	assert.Equal(t, appliedText(1), action.Text)
	assert.True(t, action.Changed)
}

func TestTheTerraformRealizerReportsTheDirectoryOfAnInitThatFailed(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(errors.New("no backend credentials"))

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "initializing the root module at "+theModuleDir)
	assert.Contains(t, err.Error(), "no backend credentials")
	terraform.AssertNotCalled(t, "Plan", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerReportsTheDirectoryOfAPlanThatFailed(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).
		Return(reportsNone, nil, errors.New("the zone does not exist"))

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "planning the root module at "+theModuleDir)
	assert.Contains(t, err.Error(), "the zone does not exist")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerRefusesAPlanTerraformNeverWrote(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone, nil, nil)

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "planning the root module at "+theModuleDir)
	assert.Contains(t, err.Error(), "terraform answered no plan document")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestTheTerraformRealizerReportsTheDirectoryOfAnApplyThatFailed(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges,
		planOf(tfjson.Actions{tfjson.ActionCreate}), nil)
	terraform.EXPECT().Apply(mock.Anything, theModuleDir).Return(errors.New("the record is taken"))

	_, err := r.Realize(rootModule(), plain)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "applying the root module at "+theModuleDir)
	assert.Contains(t, err.Error(), "the record is taken")
}

func TestADryRunPlansTheRootModuleAndAppliesNothing(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges,
		planOf(tfjson.Actions{tfjson.ActionCreate}), nil)

	action, err := r.Realize(rootModule(), managercontroller.Options{DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, wouldApplyText(1), action.Text)
	assert.False(t, action.Changed)
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestADryRunOfARootModuleWithNothingToChangeAnswersKept(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone,
		planOf(tfjson.Actions{tfjson.ActionNoop}), nil)

	action, err := r.Realize(rootModule(), managercontroller.Options{DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, "kept the root module at "+theModuleDir, action.Text)
	assert.False(t, action.Changed)
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestADryRunRefusesAPlanTheTwoAnswersDoNotAgreeOn(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges,
		planOf(tfjson.Actions{tfjson.ActionNoop}), nil)

	_, err := r.Realize(rootModule(), managercontroller.Options{DryRun: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "do not agree on")
}

func TestForceAppliesARootModuleWhosePlanHoldsNothingToChange(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone,
		planOf(tfjson.Actions{tfjson.ActionNoop}), nil)
	terraform.EXPECT().Apply(mock.Anything, theModuleDir).Return(nil)

	action, err := r.Realize(rootModule(), managercontroller.Options{Force: true})
	require.NoError(t, err)
	assert.Equal(t, appliedText(0), action.Text)
	assert.True(t, action.Changed)
}

func TestForceStillRefusesAPlanTheTwoAnswersDoNotAgreeOn(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsChanges,
		planOf(tfjson.Actions{tfjson.ActionNoop}), nil)

	_, err := r.Realize(rootModule(), managercontroller.Options{Force: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "do not agree on")
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}

func TestForceInADryRunStillAppliesNothing(t *testing.T) {
	r, terraform := terraformRealizer(t)
	terraform.EXPECT().Init(mock.Anything, theModuleDir).Return(nil)
	terraform.EXPECT().Plan(mock.Anything, theModuleDir).Return(reportsNone,
		planOf(tfjson.Actions{tfjson.ActionNoop}), nil)

	action, err := r.Realize(rootModule(), managercontroller.Options{DryRun: true, Force: true})
	require.NoError(t, err)
	assert.Equal(t, wouldApplyText(0), action.Text)
	assert.False(t, action.Changed)
	terraform.AssertNotCalled(t, "Apply", mock.Anything, mock.Anything)
}
