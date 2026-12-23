package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

// Mistral Vibe's clipboard script, verbatim from 3.2.9 (unchanged since 3.2.4;
// vibe/cli-rust/src/paste_image/powershell.rs).
const vibeClipboardScript = `$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
Add-Type -AssemblyName System.Windows.Forms, System.Drawing
$clipboard = [Windows.Forms.Clipboard]
$files = $clipboard::GetFileDropList()
if ($files.Count -gt 0) { 'files'; $files; exit }
$hasText = $clipboard::ContainsText()
if ($text -and $hasText) { 'text'; $clipboard::GetText(); exit }
$png = $clipboard::GetData('PNG')
$stream = [IO.MemoryStream]::new()
if ($png -is [IO.Stream]) { $png.CopyTo($stream) }
elseif ($image = $clipboard::GetImage()) { $image.Save($stream, [Drawing.Imaging.ImageFormat]::Png) }
if ($stream.Length -gt 0) { 'image'; [Convert]::ToBase64String($stream.ToArray()); exit }
'empty'`

func encodePowerShell(script string) string {
	var raw []byte
	for _, unit := range utf16.Encode([]rune(script)) {
		raw = append(raw, byte(unit), byte(unit>>8))
	}
	return base64.StdEncoding.EncodeToString(raw)
}

// vibePaste runs powershell.exe the way Vibe does in WSL mode. textFirst is
// the line Vibe puts in front of the script.
func vibePaste(s *shimEnv, textFirst string) (string, string, int) {
	return s.run(nil, "powershell.exe", "-NoProfile", "-NonInteractive", "-STA",
		"-EncodedCommand", encodePowerShell("$text = "+textFirst+"\n"+vibeClipboardScript))
}

func TestShimVibePastesScreenshot(t *testing.T) {
	// Large enough that the base64 would wrap without -w 0.
	image := append(append([]byte{}, testPNG...), bytes.Repeat([]byte{0, 1, 2, 0xff}, 5000)...)
	s := newShimEnv(t, &fakeHostClipboard{images: true, image: image, text: "caption"})
	out, errOut, code := vibePaste(s, "$false")
	kind, payload, _ := strings.Cut(out, "\n")
	if code != 0 || kind != "image" {
		t.Fatalf("exit %d, kind %q (err %q), want an image", code, kind, errOut)
	}
	got, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload))
	if err != nil || !bytes.Equal(got, image) {
		t.Fatalf("payload decodes to %d bytes, %v; want the %d-byte image", len(got), err, len(image))
	}
	if left, _ := os.ReadDir(s.tmp); len(left) != 0 {
		t.Errorf("temp files left behind: %v", left)
	}

	// With $text set, Vibe wants the text first.
	if out, _, code := vibePaste(s, "$true"); code != 0 || out != "text\ncaption\n" {
		t.Errorf("text first = %d %q", code, out)
	}
}

func TestShimVibePastesCopiedPhotoUnconverted(t *testing.T) {
	photo := []byte("\xff\xd8\xff\xe0original jpeg bytes")
	s := newShimEnv(t, &fakeHostClipboard{images: true, image: testPNG, fileType: "image/jpeg", file: photo})
	out, errOut, code := vibePaste(s, "$false")
	kind, path, _ := strings.Cut(strings.TrimSuffix(out, "\n"), "\n")
	if code != 0 || kind != "files" || filepath.Ext(path) != ".jpg" || filepath.Dir(path) != filepath.Join(s.tmp, "vibe-pasted-images") {
		t.Fatalf("exit %d, output %q (err %q), want a .jpg file", code, out, errOut)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, photo) {
		t.Errorf("file holds %q, %v; want the original bytes", got, err)
	}
}

func TestShimVibeWithoutImage(t *testing.T) {
	s := newShimEnv(t, &fakeHostClipboard{images: true, text: "only text"})
	if out, errOut, code := vibePaste(s, "$false"); code != 0 || out != "empty\n" {
		t.Errorf("no image = %d %q (err %q), want empty", code, out, errOut)
	}
	s = newShimEnv(t, &fakeHostClipboard{failWith: errClipboardTimeout})
	if out, _, code := vibePaste(s, "$false"); code == 0 || out != "" {
		t.Errorf("failing bridge = %d %q, want a failure", code, out)
	}
}

func TestShimRejectsOtherEncodedScripts(t *testing.T) {
	clip := &fakeHostClipboard{images: true, image: testPNG, text: "keep"}
	s := newShimEnv(t, clip)
	for _, encoded := range []string{
		encodePowerShell("Set-Clipboard -Value 'x'"),
		encodePowerShell("Get-Clipboard -Raw; Remove-Item C:\\x"),
		"not base64!",
		"",
	} {
		if out, _, code := s.run(nil, "powershell.exe", "-NoProfile", "-EncodedCommand", encoded); code != 1 || out != "" {
			t.Errorf("encoded %q = %d %q, want exit 1 and no output", encoded, code, out)
		}
	}
	if clip.text != "keep" {
		t.Errorf("the host clipboard changed to %q", clip.text)
	}
}
