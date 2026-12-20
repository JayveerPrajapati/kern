package langparse

import "testing"

func TestPolyglotRegressionNoPhantomSelfCallsAndShellCalls(t *testing.T) {
	t.Run("shell bare command calls", func(t *testing.T) {
		src := []byte("helper_sh() {\n  echo ok\n}\n\nprocess_sh() {\n  helper_sh arg1\n}\n")
		_, calls, _, _, err := ExtractForeignRegex("lib.sh", src, "shell")
		if err != nil {
			t.Fatalf("ExtractForeignRegex: %v", err)
		}
		if len(calls["helper_sh"]) != 0 {
			t.Fatalf("helper_sh callees = %+v, want 0", calls["helper_sh"])
		}
		found := false
		for _, c := range calls["process_sh"] {
			if c.Target == "helper_sh" {
				found = true
			}
		}
		if !found {
			t.Fatalf("process_sh callees = %+v, want helper_sh", calls["process_sh"])
		}
	})

	t.Run("java method declaration not self-call", func(t *testing.T) {
		src := []byte("class App {\n  int helperJava(int x) {\n    return x + 1;\n  }\n  int run() {\n    return helperJava(1);\n  }\n}\n")
		_, calls, _, _, err := ExtractForeignRegex("App.java", src, "java")
		if err != nil {
			t.Fatalf("ExtractForeignRegex: %v", err)
		}
		if len(calls["App.helperJava"]) != 0 {
			t.Fatalf("App.helperJava callees = %+v, want 0", calls["App.helperJava"])
		}
	})

	t.Run("ruby method declaration not self-call", func(t *testing.T) {
		src := []byte("class RubyWorker\n  def helper_rb(x)\n    x + 1\n  end\n  def run\n    helper_rb(1)\n  end\nend\n")
		_, calls, _, _, err := ExtractForeignRegex("worker.rb", src, "ruby")
		if err != nil {
			t.Fatalf("ExtractForeignRegex: %v", err)
		}
		if len(calls["RubyWorker.helper_rb"]) != 0 {
			t.Fatalf("RubyWorker.helper_rb callees = %+v, want 0", calls["RubyWorker.helper_rb"])
		}
	})
}
