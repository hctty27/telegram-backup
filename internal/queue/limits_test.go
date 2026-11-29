package queue

import "testing"

func TestWorkerLimits(t *testing.T){
 if err:=DefaultWorkerLimits().Validate();err!=nil{t.Fatal(err)}
 for _,tc:=range []struct{limits WorkerLimits;valid bool}{
  {WorkerLimits{1,1},true},{WorkerLimits{16,16},true},
  {WorkerLimits{0,2},false},{WorkerLimits{2,0},false},
  {WorkerLimits{17,2},false},{WorkerLimits{2,17},false},
 }{
  if (tc.limits.Validate()==nil)!=tc.valid{t.Fatalf("unexpected validation: %+v",tc)}
 }
}
