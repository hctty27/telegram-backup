package monitor
import("context";"io";"strings";"testing";"time")
func TestProgressLifecycle(t *testing.T){
 m:=New()
 ctx,end:=m.Begin(context.Background(),"download:1",1,"download",3)
 if _,err:=io.Copy(Writer(ctx,io.Discard),strings.NewReader("abc"));err!=nil{t.Fatal(err)}
 s:=m.Snapshot();if len(s)!=1||s[0].Bytes!=3||s[0].Total!=3{t.Fatalf("unexpected snapshot: %+v",s)}
 _,next:=m.Begin(context.Background(),"download:1",1,"download",3)
 end()
 if len(m.Snapshot())!=1{t.Fatal("old completion removed new transfer")}
 next()
 if len(m.Snapshot())!=0{t.Fatal("transfer leaked")}
}

func TestProgressPhasesDoNotCountResumeOrVerificationAsSpeed(t *testing.T){
 m:=New()
 ctx,end:=m.Begin(context.Background(),"download:1",1,"download",100)
 defer end()
 SetPhase(ctx,WaitingTelegram)
 Report(ctx,60)
 s:=m.Snapshot()[0]
 if s.Phase!=WaitingTelegram||s.Bytes!=60||s.Speed!=0{t.Fatalf("resume inflated speed: %+v",s)}
 SetPhase(ctx,Downloading)
 Report(ctx,100)
 s=m.Snapshot()[0]
 if s.Phase!=Downloading||s.Bytes!=100||s.Speed<=0{t.Fatalf("missing transfer speed: %+v",s)}
 SetPhase(ctx,Verifying)
 s=m.Snapshot()[0]
 if s.Phase!=Verifying||s.Speed!=0||s.Bytes!=100{t.Fatalf("verification inflated speed: %+v",s)}
}
func TestOldPhaseCallbackCannotChangeReplacement(t *testing.T){
 m:=New()
 old,endOld:=m.Begin(context.Background(),"download:1",1,"download",100)
 defer endOld()
 current,end:=m.Begin(context.Background(),"download:1",1,"download",100)
 defer end()
 SetPhase(current,Downloading)
 SetPhase(old,WaitingTelegram)
 if s:=m.Snapshot()[0];s.Phase!=Downloading{t.Fatalf("stale callback changed phase: %+v",s)}
}

func TestUploadProgressSeparatesSentAndAcknowledgedBytes(t *testing.T) {
	m := New()
	ctx, end := m.Begin(context.Background(), "upload:1", 1, "upload", 100)
	defer end()

	SetPhase(ctx, Uploading)
	time.Sleep(10 * time.Millisecond)
	ReportSent(ctx, 40)
	s := m.Snapshot()[0]
	if s.Bytes != 0 || s.SentBytes != 40 || s.Speed <= 0 {
		t.Fatalf("in-flight upload progress was not reported: %+v", s)
	}

	SetPhase(ctx, AwaitingAcknowledgement)
	s = m.Snapshot()[0]
	if s.Phase != AwaitingAcknowledgement || s.Speed != 0 || s.SentBytes != 40 {
		t.Fatalf("acknowledgement wait was not represented: %+v", s)
	}

	Report(ctx, 40)
	s = m.Snapshot()[0]
	if s.Bytes != 40 || s.SentBytes != 40 {
		t.Fatalf("provider acknowledgement was not committed: %+v", s)
	}
}

func TestUploadProgressRollsBackToProviderAcknowledgement(t *testing.T) {
	m := New()
	ctx, end := m.Begin(context.Background(), "upload:2", 1, "upload", 100)
	defer end()

	SetPhase(ctx, Uploading)
	ReportSent(ctx, 80)
	Report(ctx, 60)
	s := m.Snapshot()[0]
	if s.Bytes != 60 || s.SentBytes != 60 || s.Speed != 0 {
		t.Fatalf("unacknowledged bytes were not rolled back: %+v", s)
	}
}
