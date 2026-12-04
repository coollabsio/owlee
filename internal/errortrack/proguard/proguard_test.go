package proguard

import (
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func load(t *testing.T) (*Mapping, []byte) {
	t.Helper()
	data, err := os.ReadFile("testdata/mapping.txt")
	if err != nil {
		t.Fatal(err)
	}
	mapping, err := Parse(string(data))
	if err != nil {
		t.Fatal(err)
	}
	return mapping, data
}

func TestUUIDMatchesSentryCLI(t *testing.T) {
	_, data := load(t)
	// `sentry-cli proguard uuid testdata/mapping.txt` with sentry-cli 3.8.2.
	if got := UUID(data).String(); got != "c1bb4b30-c7f3-567b-8570-7b842517b44c" {
		t.Fatalf("got %s", got)
	}
}

func TestFrames(t *testing.T) {
	mapping, _ := load(t)
	checkout, listener := "com.example.shop.CheckoutActivity", "com.example.shop.CheckoutActivity$Listener"
	for _, test := range []struct {
		name          string
		class, method string
		line          int
		want          []Frame
	}{
		{"one line", "com.example.shop.a", "onCreate", 1, []Frame{{checkout, "onCreate", "CheckoutActivity.kt", 20}}},
		{"line range", "com.example.shop.a", "onCreate", 5, []Frame{{checkout, "onCreate", "CheckoutActivity.kt", 23}}},
		{"inline chain, innermost first, with the inlined class's file", "com.example.shop.a", "onCreate", 3, []Frame{
			{"com.example.shop.PriceKt", "format", "Price.kt", 9},
			{checkout, "onCreate", "CheckoutActivity.kt", 21},
		}},
		{"overload by line", "com.example.shop.a", "a", 1, []Frame{{checkout, "parseTotal", "CheckoutActivity.kt", 30}}},
		{"other overload", "com.example.shop.a", "a", 2, []Frame{{checkout, "parseTotal", "CheckoutActivity.kt", 40}}},
		{"no line info keeps the line", "com.example.shop.a", "b", 17, []Frame{{checkout, "submit", "CheckoutActivity.kt", 17}}},
		{"no frame line: the outermost entry of the first group", "com.example.shop.a", "onCreate", 0, []Frame{{checkout, "onCreate", "CheckoutActivity.kt", 0}}},
		{"inner class without a source file", "com.example.shop.a$a", "onClick", 1, []Frame{{listener, "onClick", "CheckoutActivity.java", 50}}},
		{"method not at that line keeps its name", "com.example.shop.a", "onCreate", 99, []Frame{{checkout, "onCreate", "CheckoutActivity.kt", 99}}},
		{"unknown method", "com.example.shop.a", "zz", 4, []Frame{{checkout, "zz", "CheckoutActivity.kt", 4}}},
		{"unknown class", "com.example.shop.z", "a", 1, nil},
	} {
		if got := mapping.Frames(test.class, test.method, test.line); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: got %+v, want %+v", test.name, got, test.want)
		}
	}
}

func TestClass(t *testing.T) {
	mapping, _ := load(t)
	if got, ok := mapping.Class("com.example.shop.c"); !ok || got != "com.example.shop.OrderException" {
		t.Fatalf("got %q %v", got, ok)
	}
	if _, ok := mapping.Class("java.lang.IllegalStateException"); ok {
		t.Fatal("a class the mapping does not name is unknown")
	}
}

func TestRetraceInlineChain(t *testing.T) {
	// R8's InlineWithLineNumbersStackTrace, as rust-proguard tests it.
	mapping, err := Parse(`com.android.tools.r8.naming.retrace.Main -> com.android.tools.r8.naming.retrace.Main:
    1:1:void main(java.lang.String[]):101:101 -> main
    2:4:void method1(java.lang.String):94:96 -> main
    2:4:void main(java.lang.String[]):102 -> main
    5:5:void method2(int):86:86 -> main
    5:5:void method1(java.lang.String):96 -> main
    5:5:void main(java.lang.String[]):102 -> main
    6:7:void method3(long):80:81 -> main
    6:7:void method2(int):88 -> main
    6:7:void method1(java.lang.String):96 -> main
    6:7:void main(java.lang.String[]):102 -> main
`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, frame := range mapping.Frames("com.android.tools.r8.naming.retrace.Main", "main", 7) {
		got = append(got, frame.Method+"("+frame.File+":"+strconv.Itoa(frame.Line)+")")
	}
	want := "method3(Main.java:81) method2(Main.java:88) method1(Main.java:96) main(Main.java:102)"
	if strings.Join(got, " ") != want {
		t.Fatalf("got %s", strings.Join(got, " "))
	}
}

func TestFileNames(t *testing.T) {
	for class, want := range map[string]string{
		"com.example.MainKt":                              "Main.kt",
		"com.example.ComposableSingletons$MainActivityKt": "MainActivity.kt",
		"com.example.Main$Inner":                          "Main.java",
		"Root":                                            "Root.java",
	} {
		if got := synthesizeFile(class, ""); got != want {
			t.Errorf("%s: got %s, want %s", class, got, want)
		}
	}
	if got := synthesizeFile("com.example.Main$Inner", "Main.kt"); got != "Main.kt" {
		t.Errorf("got %s", got)
	}
}

func TestRefusesFilesThatAreNotMappings(t *testing.T) {
	for _, test := range []struct{ text, want string }{
		{"", "it has no class line, so it is not a ProGuard mapping"},
		{"# just a comment\nhello world\n", "it has no class line, so it is not a ProGuard mapping"},
		{"a -> b:\n" + strings.Repeat("x", MaxLineBytes+1) + "\n", "line 2 is longer than 65536 bytes"},
	} {
		if _, err := Parse(test.text); err == nil || err.Error() != test.want {
			t.Errorf("got %v, want %s", err, test.want)
		}
	}
}

func TestCRLFAndFieldsAndComments(t *testing.T) {
	mapping, err := Parse("a.B -> x:\r\n    int count -> a\r\n    # {\"id\":\"com.android.tools.r8.synthesized\"}\r\n    1:2:void run():7:8 -> a\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := mapping.Frames("x", "a", 2); !reflect.DeepEqual(got, []Frame{{"a.B", "run", "B.java", 8}}) {
		t.Fatalf("got %+v", got)
	}
}
