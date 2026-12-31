package runtime

import (
	"testing"
	"time"

	"github.com/eslzzyl/krkrgo/internal/assets"
	"github.com/eslzzyl/krkrgo/internal/tjs"
)

func TestWaveSoundBufferLabelsAreNamedDictionary(t *testing.T) {
	session := NewSession(DefaultServices(), 20_000)
	t.Cleanup(func() { _ = session.Close() })
	soundValue := evalSoundValue(t, session, "sound = new WaveSoundBuffer()")
	sound := session.Services.Sound(soundValue.ObjectRef().Object)
	if err := sound.OpenAudio(assets.Audio{
		Channels:   1,
		SampleRate: 44_100,
		Samples:    make([]int16, 88_200),
	}, assets.LoopInfo{Labels: []assets.Label{{Name: "start", Position: 44_100}}}); err != nil {
		t.Fatalf("open labeled sound: %v", err)
	}

	labels := evalSoundValue(t, session, "labels = sound.labels")
	if got, want := evalSoundText(t, session, "labels.start.name + \"|\" + labels.start.samplePosition + \"|\" + labels.start.position + \"|\" + (labels === sound.labels)"), "start|44100|1000|1"; got != want {
		t.Fatalf("named sound label = %q, want %q", got, want)
	}
	if value, err := session.Evaluate("labels.missing"); err != nil || !value.IsVoid() {
		t.Fatalf("missing sound label = %v, err=%v; want void", value, err)
	}
	if err := session.Services.invalidateWaveSoundLabels(session.VM, soundValue, &session.Budget); err != nil {
		t.Fatalf("invalidate sound labels: %v", err)
	}
	if valid, _ := session.VM.IsValid(labels).Int(); valid != 0 {
		t.Fatal("cached sound label dictionary remains valid after invalidation")
	}
	if value, err := session.Evaluate("sound.labels.start.samplePosition"); err != nil || value.IntegerValue() != 44_100 {
		t.Fatalf("rebuilt sound label position = %v, err=%v", value, err)
	}
}

func TestWaveSoundBufferMissingLabelOnEmptySound(t *testing.T) {
	session := NewSession(DefaultServices(), 10_000)
	t.Cleanup(func() { _ = session.Close() })
	evalSoundValue(t, session, "sound = new WaveSoundBuffer()")
	if labels := evalSoundValue(t, session, "sound.labels"); labels.Kind() != tjs.KindObject {
		t.Fatalf("sound.labels = %v, want a dictionary object", labels)
	}
	if value, err := session.Evaluate("sound.labels.start"); err != nil || !value.IsVoid() {
		t.Fatalf("missing label on empty sound = %v, err=%v; want void", value, err)
	}
}

func TestRealtimeSoundLabelsAvailableBeforePCM(t *testing.T) {
	session := NewSession(DefaultServices(), 20_000)
	defer session.Close()
	value := evalSoundValue(t, session, "sound = new WaveSoundBuffer()")
	sound := session.Services.Sound(value.ObjectRef().Object)
	info := assets.LoopInfo{Labels: []assets.Label{{Name: "intro", Position: 8_000}}}
	generation := sound.beginAsyncOpen()
	sound.openLabels = info.Labels
	sound.publishOpenFormat(generation, waveSoundFormat{rate: 16_000, channels: 2})
	finish := func() {
		session.Services.audioMu.Lock()
		defer session.Services.audioMu.Unlock()
		session.Services.commitAsyncSoundOpen(sound, generation, assets.Audio{
			Channels: 2, SampleRate: 16_000, Samples: make([]int16, 32_000),
		}, info, nil)
	}
	type result struct {
		value tjs.Value
		err   error
	}
	done := make(chan result, 1)
	go func() {
		got, err := session.Evaluate(`labels = sound.labels; sound.frequency + "|" + sound.channels + "|" + sound.bits + "|" + labels.intro.samplePosition + "|" + labels.intro.position`)
		done <- result{got, err}
	}()
	select {
	case got := <-done:
		if got.err != nil || got.value.Text() != "16000|2|16|8000|500" {
			t.Fatalf("format and labels during decode = %v, %v", got.value, got.err)
		}
	case <-time.After(time.Second):
		finish()
		<-done
		t.Fatal("labels remained blocked until PCM completion")
	}
	finish()
	if got, err := session.Evaluate(`(labels === sound.labels) && sound.labels.intro.position == 500`); err != nil || got.IntegerValue() != 1 {
		t.Fatalf("labels after PCM completion = %v, %v", got, err)
	}
}

func TestWaveSoundBufferOpenBytesWithoutSLIInvalidatesLabels(t *testing.T) {
	session := NewSession(DefaultServices(), 20_000)
	t.Cleanup(func() { _ = session.Close() })
	soundValue := evalSoundValue(t, session, "sound = new WaveSoundBuffer()")
	sound := session.Services.Sound(soundValue.ObjectRef().Object)
	if err := sound.OpenAudio(assets.Audio{
		Channels:   1,
		SampleRate: 44_100,
		Samples:    make([]int16, 882),
	}, assets.LoopInfo{Labels: []assets.Label{{Name: "start", Position: 441}}}); err != nil {
		t.Fatalf("open labeled sound: %v", err)
	}
	cached := evalSoundValue(t, session, "sound.labels")
	if _, err := session.Evaluate("sound.openBytes(" + tjsOctetLiteral(testTCWFMonoFixture()) + ")"); err != nil {
		t.Fatalf("open unlabeled TCWF sound: %v", err)
	}
	if valid, _ := session.VM.IsValid(cached).Int(); valid != 0 {
		t.Fatal("cached sound labels remain valid after opening an unlabeled stream")
	}
	if value, err := session.Evaluate("sound.labels.start"); err != nil || !value.IsVoid() {
		t.Fatalf("label after opening unlabeled stream = %v, err=%v; want void", value, err)
	}
}
