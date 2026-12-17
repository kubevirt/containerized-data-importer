/*
Copyright 2026 The CDI Authors.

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

package operator

import (
	"encoding/json"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	rbacv1 "k8s.io/api/rbac/v1"

	cdicluster "kubevirt.io/containerized-data-importer/pkg/operator/resources/cluster"
)

// nonrootV2Use is the only SCC permission CDI grants. It is written independently of the
// production rule, so that the assertions are not tautological.
var nonrootV2Use = rbacv1.PolicyRule{
	APIGroups:     []string{"security.openshift.io"},
	Resources:     []string{"securitycontextconstraints"},
	ResourceNames: []string{"nonroot-v2"},
	Verbs:         []string{"use"},
}

// sccRules returns every rule that can apply to SecurityContextConstraints, including rules
// with wildcard API groups or resources, whatever their verbs and resource names.
func sccRules(rules []rbacv1.PolicyRule) []rbacv1.PolicyRule {
	var result []rbacv1.PolicyRule
	for _, rule := range rules {
		if (slices.Contains(rule.APIGroups, "security.openshift.io") || slices.Contains(rule.APIGroups, rbacv1.APIGroupAll)) &&
			(slices.Contains(rule.Resources, "securitycontextconstraints") || slices.Contains(rule.Resources, rbacv1.ResourceAll)) {
			result = append(result, rule)
		}
	}
	return result
}

var _ = Describe("SCC permissions in CDI RBAC", func() {
	It("should grant use of nonroot-v2 only through the controller ClusterRole", func() {
		resources, err := cdicluster.CreateAllStaticResources(&cdicluster.FactoryArgs{Namespace: "cdi"})
		Expect(err).ToNot(HaveOccurred())

		foundControllerRole := false
		for _, resource := range resources {
			role, ok := resource.(*rbacv1.ClusterRole)
			if !ok {
				continue
			}
			if role.Name == "cdi" {
				foundControllerRole = true
				Expect(sccRules(role.Rules)).To(ConsistOf(nonrootV2Use), "SCC rules of ClusterRole cdi")
			} else {
				Expect(sccRules(role.Rules)).To(BeEmpty(), "SCC rules of ClusterRole %s", role.Name)
			}
		}
		Expect(foundControllerRole).To(BeTrue(), "ClusterRole cdi not found")
	})

	It("should grant the operator use of nonroot-v2 and no other SCC permission", func() {
		Expect(sccRules(getClusterPolicyRules())).To(ConsistOf(nonrootV2Use))
		// The operator's namespaced rules include the rules of every CDI component Role.
		Expect(sccRules(getNamespacedPolicyRules())).To(BeEmpty())
	})

	It("should carry the same SCC permissions in the CSV", func() {
		csv, err := NewClusterServiceVersion(&ClusterServiceVersionData{CsvVersion: "1.0.0", Namespace: "cdi"})
		Expect(err).ToNot(HaveOccurred())
		strategy := csvStrategySpec{}
		Expect(json.Unmarshal(csv.Spec.InstallStrategy.StrategySpecRaw, &strategy)).To(Succeed())

		Expect(strategy.ClusterPermissions).ToNot(BeEmpty())
		for _, p := range strategy.ClusterPermissions {
			Expect(p.ServiceAccountName).To(Equal(serviceAccountName))
			Expect(sccRules(p.Rules)).To(ConsistOf(nonrootV2Use), "SCC rules of CSV clusterPermissions")
		}
		for _, p := range strategy.Permissions {
			Expect(sccRules(p.Rules)).To(BeEmpty(), "SCC rules of CSV permissions")
		}
	})
})
