package backup

import "testing"

func TestAdmissionSettingsValidation(t *testing.T){
 if err:=DefaultAdmissionSettings().Validate();err!=nil{t.Fatal(err)}
 for _,tc:=range []struct{s AdmissionSettings;valid bool}{
  {AdmissionSettings{2,1,60},true},
  {AdmissionSettings{64,64,3600},true},
  {AdmissionSettings{1,1,60},false},
  {AdmissionSettings{65,1,60},false},
  {AdmissionSettings{8,9,300},false},
  {AdmissionSettings{8,0,300},false},
  {AdmissionSettings{8,4,59},false},
  {AdmissionSettings{8,4,3601},false},
 }{
  if (tc.s.Validate()==nil)!=tc.valid{t.Fatalf("unexpected validation: %+v",tc)}
 }
}
