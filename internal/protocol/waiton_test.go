package protocol

import "testing"

func TestParseWaitOn(t *testing.T) {
	for in, want := range map[string]string{
		"review,decision":                        "decision,review",
		" Blocked , review,blocked":              "review,blocked",
		"stage":                                  "stage",
		"none":                                   "none",
		"default":                                "default",
		"hook:gpu-jobs":                          "hook:gpu-jobs",
		"hook:GPU-Jobs:Job-8812":                 "hook:gpu-jobs:Job-8812",
		"review,hook:gpu-jobs:job-1,hook:gpu-jobs:job-1": "review,hook:gpu-jobs:job-1",
	} {
		got, err := ParseWaitOn(in)
		if err != nil || got != want {
			t.Fatalf("ParseWaitOn(%q) = %q, %v；想要 %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", ",", "deploy", "none,review", "default,stage", "none,hook:gpu-jobs", "hook:", "hook:gpu-jobs:", "hook:-bad"} {
		if _, err := ParseWaitOn(in); err == nil {
			t.Fatalf("ParseWaitOn(%q) 应报错", in)
		}
	}
	items := ParseHookWaitItems("review,hook:gpu-jobs:Job-8812,hook:alerts")
	if len(items) != 2 || items[0].Source != "gpu-jobs" || items[0].Corr != "Job-8812" || items[1].Source != "alerts" || items[1].Corr != "" {
		t.Fatalf("ParseHookWaitItems got %+v", items)
	}
}
