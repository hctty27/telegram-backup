package monitor
import("context";"io";"strings";"testing")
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
