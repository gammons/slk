package spell

import (
	"fmt"
	"testing"
	"testing/synctest"
)

func misspelledHelo(word string) bool { return word != "helo" }

func TestAsyncAnswersAfterChecking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		checked := 0
		a := NewAsync(misspelledHelo, func() { checked++ })
		if a.Misspelled("helo") || a.Misspelled("hello") {
			t.Error("a word not checked yet was reported misspelled")
		}
		synctest.Wait()
		if checked == 0 {
			t.Error("checked was not called")
		}
		if !a.Misspelled("helo") {
			t.Error("helo is not reported after checking")
		}
		if a.Misspelled("hello") {
			t.Error("hello is reported misspelled")
		}
	})
}

func TestAsyncChecksEachWordOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		spelled, checked := 0, 0
		a := NewAsync(func(string) bool { spelled++; return false }, func() { checked++ })
		for range 100 {
			a.Misspelled("helo")
		}
		synctest.Wait()
		for range 100 {
			a.Misspelled("helo")
		}
		synctest.Wait()
		if spelled != 1 || checked != 1 {
			t.Errorf("spelled %d times and announced %d times, want once each", spelled, checked)
		}
	})
}

func TestAsyncNeverBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		a := NewAsync(func(string) bool { <-release; return false }, func() {})
		for i := range 5000 {
			if a.Misspelled(fmt.Sprint("word", i)) {
				t.Fatal("answered while the check was blocked")
			}
		}
		close(release)
		synctest.Wait()
		for i := range 5000 {
			if !a.Misspelled(fmt.Sprint("word", i)) {
				t.Fatalf("word%d was never checked", i)
			}
		}
	})
}

// checked sends to the program, whose drawing asks Misspelled again.
func TestAsyncCallsCheckedUnlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var a *Async
		got := false
		a = NewAsync(misspelledHelo, func() { got = a.Misspelled("helo") })
		a.Misspelled("helo")
		synctest.Wait()
		if !got {
			t.Error("the answer was not ready when checked was called")
		}
	})
}
