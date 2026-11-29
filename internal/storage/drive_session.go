package storage

import (
 "context"
 "errors"
 "fmt"
 "time"
)

type managedDriveSession struct{
 m *Managed
 remote int64
 id string
 prepared preparedUpload
}
func(s *managedDriveSession)purpose()string{
 return fmt.Sprintf("drive-upload-session:%d:%s:%d:%s:v1",s.remote,s.id,s.prepared.bytes,s.prepared.sha256)
}
func(s *managedDriveSession)load(ctx context.Context)(string,error){
 var ciphertext []byte
 var size *int64
 var digest *string
 err:=s.m.Pool.QueryRow(ctx,"SELECT session_ciphertext,session_size,session_sha256 FROM drive_object_intents WHERE remote_id=$1 AND object_id=$2 AND kind='file'",s.remote,s.id).Scan(&ciphertext,&size,&digest)
 if err!=nil{return "",errors.New("could not read Drive upload checkpoint")}
 if ciphertext==nil{return "",nil}
 if size==nil||digest==nil||*size!=s.prepared.bytes||*digest!=s.prepared.sha256{return "",errors.New("Drive upload checkpoint source mismatch")}
 plain,err:=s.m.Box.Open(s.purpose(),ciphertext)
 if err!=nil{return "",errors.New("could not open Drive upload checkpoint")}
 defer clear(plain)
 uri:=string(plain)
 if !safeDriveURL(uri,true){return "",errors.New("invalid stored Drive upload session")}
 return uri,nil
}
func(s *managedDriveSession)save(ctx context.Context,uri string)error{
 if !safeDriveURL(uri,true)||len(uri)>16384{return errors.New("invalid Drive upload session")}
 plain:=[]byte(uri);defer clear(plain)
 sealed,err:=s.m.Box.Seal(s.purpose(),plain)
 if err!=nil{return errors.New("could not seal Drive upload checkpoint")}
 save,cancel:=context.WithTimeout(context.WithoutCancel(ctx),5*time.Second);defer cancel()
 tag,err:=s.m.Pool.Exec(save,"UPDATE drive_object_intents SET session_ciphertext=$3,session_size=$4,session_sha256=$5 WHERE remote_id=$1 AND object_id=$2 AND kind='file' AND (session_ciphertext IS NULL OR (session_size=$4 AND session_sha256=$5))",s.remote,s.id,sealed,s.prepared.bytes,s.prepared.sha256)
 if err!=nil||tag.RowsAffected()!=1{return errors.New("could not persist Drive upload checkpoint")}
 return nil
}
func(m *Managed)clearDriveSession(ctx context.Context,remote int64,id string)error{
 tag,err:=m.Pool.Exec(ctx,"UPDATE drive_object_intents SET session_ciphertext=NULL,session_size=NULL,session_sha256=NULL WHERE remote_id=$1 AND object_id=$2 AND kind='file'",remote,id)
 if err!=nil||tag.RowsAffected()!=1{return errors.New("could not clear verified Drive upload checkpoint")}
 return nil
}
