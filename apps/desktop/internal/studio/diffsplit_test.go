package studio

import "testing"

func TestSplitUnifiedDiff(t *testing.T) {
	diff := `diff --git a/a.sql b/a.sql
index 1..2 100644
--- a/a.sql
+++ b/a.sql
@@ -1,3 +1,3 @@
 select 1;
--- old comment
+-- new comment

 select 2;
\ No newline at end of file
diff --git a/logo.png b/logo.png
Binary files a/logo.png and b/logo.png differ
diff --git a/new.txt b/new.txt
new file mode 100644
--- /dev/null
+++ b/new.txt
@@ -0,0 +1,2 @@
+one
+two
`
	files := splitUnifiedDiff(diff)
	if len(files) != 3 {
		t.Fatalf("got %d files, want 3", len(files))
	}
	if want := "@@ -1,3 +1,3 @@\nselect 1;\n-- old comment\nselect 2;"; files[0].Old != want {
		t.Errorf("old side = %q, want %q", files[0].Old, want)
	}
	if want := "@@ -1,3 +1,3 @@\nselect 1;\n-- new comment\nselect 2;"; files[0].New != want {
		t.Errorf("new side = %q, want %q", files[0].New, want)
	}
	if files[1] != (fileDiffText{}) {
		t.Errorf("binary file = %+v, want no text", files[1])
	}
	if want := "@@ -0,0 +1,2 @@\none\ntwo"; files[2].New != want {
		t.Errorf("added file = %q, want %q", files[2].New, want)
	}
	if got := splitUnifiedDiff(""); len(got) != 0 {
		t.Errorf("empty diff gave %d files", len(got))
	}
}
