package charts

import "testing"

func TestSpecHasData(t *testing.T) {
	if (Spec{}).HasData() {
		t.Fatal("empty spec reported HasData")
	}
	if (Spec{Datasets: []Dataset{{Values: nil}}}).HasData() {
		t.Fatal("empty-values dataset reported HasData")
	}
	if !(Spec{Datasets: []Dataset{{Values: []float64{1}}}}).HasData() {
		t.Fatal("non-empty dataset reported no data")
	}
}
