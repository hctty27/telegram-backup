package telegram

import (
 "testing"
 "context"
 "errors"
 "github.com/gotd/td/bin"
 "github.com/gotd/td/tgerr"

 "github.com/gotd/td/telegram/query/messages"
 "github.com/gotd/td/tg"
)

func TestSelectPhoto(t *testing.T) {
 small:=&tg.PhotoSize{Type:"s",W:100,H:100,Size:1000}
 large:=&tg.PhotoSize{Type:"y",W:1280,H:720,Size:300000}
 progressive:=&tg.PhotoSizeProgressive{Type:"w",W:2560,H:1440,Sizes:[]int{100,900000,5000}}
 cropped:=&tg.PhotoSize{Type:"d",W:1280,H:1280,Size:500000}
 preview:=&tg.PhotoStrippedSize{Type:"i",Bytes:[]byte{1}}
 invalid:=&tg.PhotoSize{Type:"z",W:5000,H:5000,Size:0}
 for _,sizes:=range [][]tg.PhotoSizeClass{
  {progressive,small,large,preview,invalid,cropped},
  {small,cropped,invalid,large,preview,progressive},
 } {
  v,ok:=selectPhoto(sizes,"")
  if !ok||v.kind!="w"||v.size!=900000 {t.Fatalf("best=%+v ok=%v",v,ok)}
  v,ok=selectPhoto(sizes,"s")
  if !ok||v.kind!="s"||v.size!=1000 {t.Fatalf("legacy=%+v ok=%v",v,ok)}
 }
 v,ok:=selectPhoto([]tg.PhotoSizeClass{cropped,large},"")
 if !ok||v.kind!="y" {t.Fatalf("uncropped=%+v ok=%v",v,ok)}
 v,ok=selectPhoto([]tg.PhotoSizeClass{cropped},"")
 if !ok||v.kind!="d" {t.Fatalf("fallback=%+v ok=%v",v,ok)}
 if _,ok=selectPhoto([]tg.PhotoSizeClass{preview,invalid},"");ok{t.Fatal("accepted invalid preview")}
 if _,ok=selectPhoto([]tg.PhotoSizeClass{large},"s");ok{t.Fatal("missing pinned variant accepted")}
}

func TestSelectPhotoTie(t *testing.T) {
 a:=&tg.PhotoSize{Type:"x",W:800,H:600,Size:100}
 b:=&tg.PhotoCachedSize{Type:"y",W:800,H:600,Bytes:make([]byte,200)}
 for _,sizes:=range [][]tg.PhotoSizeClass{{a,b},{b,a}} {
  v,ok:=selectPhoto(sizes,"")
  if !ok||v.kind!="y"||v.size!=200{t.Fatalf("tie=%+v ok=%v",v,ok)}
 }
}

func TestResolvePhotoLocation(t *testing.T) {
 photo:=&tg.Photo{ID:123,DCID:4,AccessHash:456,FileReference:[]byte{1},Sizes:[]tg.PhotoSizeClass{
  &tg.PhotoSize{Type:"y",W:1280,H:720,Size:5000},
  &tg.PhotoSize{Type:"s",W:100,H:100,Size:100},
 }}
 e:=messages.Elem{Msg:&tg.Message{ID:42,Media:&tg.MessageMediaPhoto{Photo:photo}}}
 for _,tc:=range []struct{request,want string; size int64}{{"","y",5000},{"photo:123:s","s",100}} {
  m,l,ok:=resolveMedia(e,tc.request)
  loc,typed:=l.(*tg.InputPhotoFileLocation)
  if !ok||!typed||loc.ThumbSize!=tc.want||m.Key!="photo:123:"+tc.want||m.Size!=tc.size||loc.ID!=123||m.DCID!=4{
   t.Fatalf("media=%+v location=%+v ok=%v",m,l,ok)
  }
 }
 if _,_,ok:=resolveMedia(e,"photo:999:y");ok{t.Fatal("wrong photo accepted")}
}
func TestResolveFullDocument(t *testing.T) {
 doc:=&tg.Document{ID:123,DCID:5,Size:5000,MimeType:"video/mp4",Attributes:[]tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName:"original.mp4"}}}
 e:=messages.Elem{Msg:&tg.Message{ID:42,Media:&tg.MessageMediaDocument{Document:doc}}}
 m,l,ok:=resolveMedia(e,"document:123")
 loc,typed:=l.(*tg.InputDocumentFileLocation)
 if !ok||!typed||loc.ThumbSize!=""||m.Size!=5000||m.Name!="original.mp4"||m.DCID!=5{t.Fatalf("media=%+v location=%+v ok=%v",m,l,ok)}
}

type failingFileInvoker struct{err error}
func(i failingFileInvoker)Invoke(context.Context,bin.Encoder,bin.Decoder)error{return i.err}
func TestFileRPCPhase(t *testing.T){
 cause:=tgerr.New(400,"LOCATION_INVALID")
 inv:=fileRPCInvoker{next:failingFileInvoker{err:cause}}
 for _,tc:=range []struct{req bin.Encoder;phase string}{
  {&tg.UploadGetFileRequest{},"get_file"},
  {&tg.UploadGetFileHashesRequest{},"get_file_hashes"},
  {&tg.UploadGetCDNFileHashesRequest{},"get_cdn_file_hashes"},
  {&tg.UploadReuploadCDNFileRequest{},"reupload_cdn_file"},
 }{
  err:=withFetchPhase("stream",inv.Invoke(context.Background(),tc.req,nil))
  if FetchPhase(err)!=tc.phase||!errors.Is(err,cause)||!tgerr.Is(err,"LOCATION_INVALID"){t.Fatalf("phase=%q error=%v",FetchPhase(err),err)}
 }
 if err:=(fileRPCInvoker{next:failingFileInvoker{}}).Invoke(context.Background(),&tg.UploadGetFileRequest{},nil);err!=nil{t.Fatal(err)}
}
