package main

import "testing"
func TestGiBSetting(t *testing.T){
 const name="TEST_TGB_GIB"
 t.Setenv(name,"")
 if n,e:=gibSetting(name,10);e!=nil||n!=10<<30{t.Fatalf("default: %d %v",n,e)}
 t.Setenv(name,"3")
 if n,e:=gibSetting(name,10);e!=nil||n!=3<<30{t.Fatalf("configured: %d %v",n,e)}
 for _,v:=range []string{"0","-1","x","999999999999999999"}{
  t.Setenv(name,v)
  if _,e:=gibSetting(name,10);e==nil{t.Errorf("accepted %q",v)}
 }
}

func TestHTTPAddressAndHealthcheck(t *testing.T){
 t.Setenv("TGB_HTTP_ADDR","")
 if httpAddress()!="127.0.0.1:8080"{t.Fatal("native default changed")}
 for _,tc:=range []struct{addr,want string}{
  {"0.0.0.0:80","http://127.0.0.1:80/api/ready"},
  {":80","http://127.0.0.1:80/api/ready"},
  {"127.0.0.1:8080","http://127.0.0.1:8080/api/ready"},
  {"[::]:80","http://[::1]:80/api/ready"},
  {"[::1]:9090","http://[::1]:9090/api/ready"},
 }{
  t.Setenv("TGB_HTTP_ADDR",tc.addr)
  if got,err:=healthcheckURL(httpAddress());err!=nil||got!=tc.want{t.Fatalf("%s: %s %v",tc.addr,got,err)}
 }
 if _,err:=healthcheckURL("bad-address");err==nil{t.Fatal("accepted invalid address")}
}
