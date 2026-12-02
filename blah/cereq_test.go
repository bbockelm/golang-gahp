package blah

import (
	"testing"

	"github.com/PelicanPlatform/classad/classad"
)

// The shape INFNBatchJob::buildSubmitAd gives CERequirements for
// +CERequirements = "RequestCpus,RequestDisk,k8s_image,Whole".
func TestCERequirements(t *testing.T) {
	ad, err := classad.Parse(`[
		CERequirements = RequestCpus == 48 && RequestDisk == 1.5e6 && k8s_image == "busybox" && Whole =?= true && Odd == foo;
		RequestCpus = 4;
		Undef = undefined
	]`)
	if err != nil {
		t.Fatal(err)
	}
	ce := CERequirements(ad)
	if len(ce) != 4 {
		t.Fatalf("terms %v", ce)
	}
	if n, ok := JobNumber(ad, "requestcpus"); !ok || n != 4 {
		t.Errorf("top-level RequestCpus wins: %v %v", n, ok)
	}
	if n, ok := JobNumber(ad, "RequestDisk"); !ok || n != 1.5e6 {
		t.Errorf("RequestDisk from CERequirements: %v %v", n, ok)
	}
	if s, ok := JobString(ad, "K8S_IMAGE"); !ok || s != "busybox" {
		t.Errorf("k8s_image: %q %v", s, ok)
	}
	if _, ok := JobAttr(ad, "Odd"); ok {
		t.Error("a non-literal term was used")
	}
	if _, ok := JobAttr(ad, "Undef"); ok {
		t.Error("an undefined top-level attribute was used")
	}
	plain, _ := classad.Parse(`[RequestCpus = 2]`)
	if n, ok := JobNumber(plain, "RequestCpus"); !ok || n != 2 || len(CERequirements(plain)) != 0 {
		t.Errorf("no CERequirements: %v %v", n, ok)
	}
}
