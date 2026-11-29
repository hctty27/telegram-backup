package telegram

import (
 "context"
 "errors"
 "fmt"
 "io"
 "strings"
 "time"

 "github.com/gotd/td/bin"
 gotd "github.com/gotd/td/telegram"
 "github.com/gotd/td/telegram/query"
 "github.com/gotd/td/telegram/query/dialogs"
 "github.com/gotd/td/telegram/query/messages"
 "github.com/gotd/td/tg"
 "github.com/hctty27/telegram-backup/internal/monitor"
)

// ErrSourceMediaChanged means a successful message lookup did not find the
// exact source attachment and expected size. Do not confuse it with a failed
// request or an expired file reference.
var ErrSourceMediaChanged=errors.New("media missing or changed since discovery")

type Media struct{
 MessageID int
 DCID int
 GroupedID int64
 Text string
 Date time.Time
 Key,Name,MIME string
 Size int64
}
type Chat struct{ID,Hash int64;Kind,Title string}
func(s *Service)ImportChats(ctx context.Context,account int64)(int,error){
 count:=0
 err:=s.authorizedConcurrent(ctx,account,func(ctx context.Context,c *gotd.Client)error{
  return query.GetDialogs(c.API()).ForEach(ctx,func(ctx context.Context,e dialogs.Elem)error{
   if e.Deleted(){return nil}
   var ch Chat
   switch p:=e.Peer.(type){
   case *tg.InputPeerChat:ch=Chat{ID:p.ChatID,Kind:"chat"};if v:=e.Entities.Chats()[p.ChatID];v!=nil{ch.Title=v.Title}
   case *tg.InputPeerChannel:ch=Chat{ID:p.ChannelID,Hash:p.AccessHash,Kind:"channel"};if v:=e.Entities.Channels()[p.ChannelID];v!=nil{ch.Title=v.Title}
   case *tg.InputPeerUser:ch=Chat{ID:p.UserID,Hash:p.AccessHash,Kind:"user"};if v:=e.Entities.Users()[p.UserID];v!=nil{ch.Title=strings.TrimSpace(v.FirstName+" "+v.LastName)}
   default:return nil
   }
   if ch.Title==""{ch.Title=fmt.Sprintf("%s %d",ch.Kind,ch.ID)}
   _,err:=s.Pool.Exec(ctx,`INSERT INTO telegram_chats(account_id,peer_kind,peer_id,access_hash,title) VALUES($1,$2,$3,$4,$5)
   ON CONFLICT(account_id,peer_kind,peer_id) DO UPDATE SET title=EXCLUDED.title,access_hash=EXCLUDED.access_hash`,account,ch.Kind,ch.ID,ch.Hash,ch.Title)
   if err==nil{count++};return err
  })
 })
 return count,err
}

// photoVariant identifies a downloadable, full image representation. Stripped
// and vector previews are not downloadable photographs.
type photoVariant struct {
 kind string
 pixels, size int64
 cropped bool
}

func selectPhoto(sizes []tg.PhotoSizeClass, requested string) (photoVariant, bool) {
 var best photoVariant
 for _, raw := range sizes {
  var v photoVariant
  var w,h int
  switch p := raw.(type) {
  case *tg.PhotoSize:
   v.kind,w,h,v.size=p.Type,p.W,p.H,int64(p.Size)
  case *tg.PhotoCachedSize:
   v.kind,w,h,v.size=p.Type,p.W,p.H,int64(len(p.Bytes))
  case *tg.PhotoSizeProgressive:
   v.kind,w,h=p.Type,p.W,p.H
   for _,n:=range p.Sizes {if int64(n)>v.size {v.size=int64(n)}}
  default:
   continue
  }
  if v.kind==""||w<=0||h<=0||v.size<=0||(requested!=""&&v.kind!=requested){continue}
  v.pixels=int64(w)*int64(h)
  // Prefer the original composition over Telegram's square cropped previews.
  v.cropped=v.kind=="a"||v.kind=="b"||v.kind=="c"||v.kind=="d"
  if best.kind=="" || (best.cropped&&!v.cropped) ||
   (best.cropped==v.cropped && (v.pixels>best.pixels ||
    (v.pixels==best.pixels && (v.size>best.size ||
     (v.size==best.size && v.kind<best.kind))))) {best=v}
 }
 return best,best.kind!=""
}

// resolveMedia uses the same location for metadata and download. A stored
// legacy photo key pins the previous variant, preserving pending/resumed jobs.
func resolveMedia(e messages.Elem, requestedKey string)(Media,tg.InputFileLocationClass,bool){
 msg,ok:=e.Msg.(*tg.Message);if !ok{return Media{},nil,false}
 m:=Media{MessageID:msg.ID,GroupedID:msg.GroupedID,Text:msg.Message,Date:time.Unix(int64(msg.Date),0).UTC()}
 if photo,ok:=e.Photo();ok{
  prefix:=fmt.Sprintf("photo:%d:",photo.ID)
  requested:=""
  if requestedKey!="" {
   if !strings.HasPrefix(requestedKey,prefix){return Media{},nil,false}
   requested=strings.TrimPrefix(requestedKey,prefix)
   if requested==""{return Media{},nil,false}
  }
  v,ok:=selectPhoto(photo.Sizes,requested);if !ok{return Media{},nil,false}
  m.DCID=photo.DCID
  m.Key=prefix+v.kind
  m.Size=v.size
  m.Name=fmt.Sprintf("photo%d_%s.jpg",photo.ID,time.Unix(int64(photo.Date),0).Format("2006-01-02_15-04-05"))
  m.MIME="image/jpeg"
  return m,photo.AsInputPhotoFileLocation(v.kind),true
 }
 file,ok:=e.File();if !ok{return Media{},nil,false}
 loc,ok:=file.Location.(*tg.InputDocumentFileLocation);if !ok{return Media{},nil,false}
 doc,ok:=e.Document();if !ok{return Media{},nil,false}
 m.Key=fmt.Sprintf("document:%d",loc.ID)
 if requestedKey!=""&&m.Key!=requestedKey{return Media{},nil,false}
 m.DCID=doc.DCID
 m.Size=doc.Size
 m.Name,m.MIME=file.Name,file.MIMEType
 if m.Name==""{m.Name=fmt.Sprintf("message-%d.bin",msg.ID)}
 return m,loc,true
}

func extract(e messages.Elem)(Media,bool){
 m,_,ok:=resolveMedia(e,"")
 return m,ok
}


type Page struct{Media []Media;First,Last int;Count int;Complete bool}

// ReadPage limits each scan to 100 messages; cursor advances only in the
// caller's durable transaction after every media record has been inserted.
func(s *Service)ReadPage(ctx context.Context,account int64,peer tg.InputPeerClass,minID,before int)(Page,error){
 var p Page
 err:=s.authorizedConcurrent(ctx,account,func(ctx context.Context,c *gotd.Client)error{
  iter:=query.Messages(c.API()).GetHistory(peer).MinID(minID).OffsetID(before).BatchSize(100).Iter()
  for iter.Next(ctx){
   e:=iter.Value()
   id:=e.Msg.GetID()
   if id<=minID|| (before>0&&id>=before){return errors.New("unexpected history ordering")}
   if p.Count==0{p.First=id}else if id>=p.Last{return errors.New("non-descending history")}
   p.Last=id;p.Count++
   if m,ok:=extract(e);ok{p.Media=append(p.Media,m)}
   if p.Count>=100{return nil}
  }
  if err:=iter.Err();err!=nil{return err}
  p.Complete=true;return nil
 })
 return p,err
}

// Fetch diagnostics identify the operation without exposing request payloads.
type fetchPhaseError struct{ phase string; cause error }
func(e *fetchPhaseError)Error()string{return "telegram "+e.phase+" failed"}
func(e *fetchPhaseError)Unwrap()error{return e.cause}
func withFetchPhase(phase string,err error)error{
 if err==nil{return nil}
 var existing *fetchPhaseError
 if errors.As(err,&existing){return err}
 return &fetchPhaseError{phase:phase,cause:err}
}
func FetchPhase(err error)string{
 var e *fetchPhaseError
 if !errors.As(err,&e){return ""}
 switch e.phase{
 case "message_lookup","file_dc","get_file","get_file_hashes","get_cdn_file_hashes","reupload_cdn_file","stream":return e.phase
 default:return ""
 }
}
type fileRPCInvoker struct{ next tg.Invoker }
func(i fileRPCInvoker)Invoke(ctx context.Context,input bin.Encoder,output bin.Decoder)error{
 err:=i.next.Invoke(ctx,input,output)
 switch input.(type){
 case *tg.UploadGetFileRequest:return withFetchPhase("get_file",err)
 case *tg.UploadGetFileHashesRequest:return withFetchPhase("get_file_hashes",err)
 case *tg.UploadGetCDNFileHashesRequest:return withFetchPhase("get_cdn_file_hashes",err)
 case *tg.UploadReuploadCDNFileRequest:return withFetchPhase("reupload_cdn_file",err)
 default:return err
 }
}

// Fetch resolves a fresh Telegram file reference for every attempt, rather
// than persisting an expiring reference. Verify the media identity and size.
func(s *Service)Fetch(ctx context.Context,account int64,peer tg.InputPeerClass,msgID int,key string,expected,offset int64,w io.Writer)error{
 monitor.SetPhase(ctx,monitor.WaitingTelegram)
 return s.authorizedConcurrent(ctx,account,func(ctx context.Context,c *gotd.Client)error{
  monitor.SetPhase(ctx,monitor.MessageLookup)
  list,err:=query.Messages(c.API()).GetMessagesWithEntities(ctx,peer,msgID);if err!=nil{return withFetchPhase("message_lookup",err)}
  for _,e:=range list{
   m,loc,ok:=resolveMedia(e,key);if !ok||m.MessageID!=msgID||m.Key!=key||m.Size!=expected||!samePeer(peer,e.Peer){continue}
   // The file's DC is not necessarily the account's primary DC. In
   // particular getFileHashes may fail before getFile can redirect.
   if m.DCID<=0{return withFetchPhase("file_dc",errors.New("media data center unavailable"))}
   monitor.SetPhase(ctx,monitor.ConnectingDC)
   inv,err:=c.FileDC(ctx,m.DCID);if err!=nil{return withFetchPhase("file_dc",err)}
   monitor.SetPhase(ctx,monitor.Downloading)
   streamCtx,watch:=monitor.WatchIdle(ctx,monitor.DownloadIdleTimeout)
   _,err=c.DownloadVia(fileRPCInvoker{next:inv},loc).WithSize(expected).WithVerify(true).WithOffset(offset).Stream(streamCtx,watch.Writer(w))
   err=watch.Finish(streamCtx,err)
   if err==nil{monitor.SetPhase(ctx,monitor.Finalizing)}
   return withFetchPhase("stream",err)
  }
  return ErrSourceMediaChanged
 })
}

func samePeer(a,b tg.InputPeerClass)bool{
 switch p:=a.(type){
 case *tg.InputPeerChat:q,ok:=b.(*tg.InputPeerChat);return ok&&q.ChatID==p.ChatID
 case *tg.InputPeerChannel:q,ok:=b.(*tg.InputPeerChannel);return ok&&q.ChannelID==p.ChannelID
 case *tg.InputPeerUser:q,ok:=b.(*tg.InputPeerUser);return ok&&q.UserID==p.UserID
 case *tg.InputPeerSelf:_,ok:=b.(*tg.InputPeerSelf);return ok
 default:return false
 }
}
