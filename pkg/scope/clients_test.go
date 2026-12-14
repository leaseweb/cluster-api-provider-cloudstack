/*
Copyright 2024 The Kubernetes Authors.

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

package scope

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	infrav1 "sigs.k8s.io/cluster-api-provider-cloudstack/api/v1beta3"
	"sigs.k8s.io/cluster-api-provider-cloudstack/pkg/cloud"
)

func testFailureDomain(uid types.UID, project string) *infrav1.CloudStackFailureDomain {
	return &infrav1.CloudStackFailureDomain{
		ObjectMeta: metav1.ObjectMeta{Name: "failure-domain-1", Namespace: project, UID: uid},
		Spec:       infrav1.CloudStackFailureDomainSpec{Name: "failure-domain-1", Project: project},
	}
}

// The cached scope holds a client bound to one resolved CloudStack project. Every field
// that can change which project that is has to be in the key, see getScopeCacheKey.
func TestScopeCacheKey(t *testing.T) {
	conf := cloud.Config{APIUrl: "http://acs/client/api", APIKey: "key", SecretKey: "secret"}

	tests := []struct {
		name  string
		a, b  *infrav1.CloudStackFailureDomain
		equal bool
	}{
		{
			name:  "same failure domain",
			a:     testFailureDomain("uid-1", "project-a"),
			b:     testFailureDomain("uid-1", "project-a"),
			equal: true,
		},
		{
			name:  "different failure domains",
			a:     testFailureDomain("uid-1", "project-a"),
			b:     testFailureDomain("uid-2", "project-b"),
			equal: false,
		},
		{
			// Identical spec, new object, and a new CloudStack project behind the unchanged
			// name. Sharing the entry means reusing a client bound to the deleted project.
			name:  "failure domain recreated under the same name",
			a:     testFailureDomain("uid-before", "project-a"),
			b:     testFailureDomain("uid-after", "project-a"),
			equal: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keyA := getScopeCacheKey(conf, tt.a)
			keyB := getScopeCacheKey(conf, tt.b)
			if (keyA == keyB) != tt.equal {
				t.Errorf("keys %q and %q: got equal=%v, want %v", keyA, keyB, keyA == keyB, tt.equal)
			}
		})
	}
}

// Different credentials must never share a scope, whatever the failure domain says.
func TestScopeCacheKeySeparatesCredentials(t *testing.T) {
	fd := testFailureDomain("uid-1", "project-a")
	confA := cloud.Config{APIUrl: "http://acs/client/api", APIKey: "key-a", SecretKey: "secret"}
	confB := cloud.Config{APIUrl: "http://acs/client/api", APIKey: "key-b", SecretKey: "secret"}

	if getScopeCacheKey(confA, fd) == getScopeCacheKey(confB, fd) {
		t.Error("scopes for different API keys share a cache key")
	}
}
