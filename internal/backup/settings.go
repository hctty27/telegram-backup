package backup

import (
 "context"
 "encoding/json"
 "errors"

 "github.com/jackc/pgx/v5"
 "github.com/jackc/pgx/v5/pgxpool"
)

// AdmissionSettings is read once per scheduling transaction. Worker concurrency
// and disk reservations are deliberately not changed by this online setting.
type AdmissionSettings struct {
 DownloadWindow int `json:"download_window"`
 ChatDownloadWindow int `json:"chat_download_window"`
 HistoryPriorityAgeSeconds int `json:"history_priority_age_seconds"`
}
func DefaultAdmissionSettings() AdmissionSettings {
 return AdmissionSettings{DownloadWindow,ChatDownloadWindow,HistoryPriorityAgeSeconds}
}
func(s AdmissionSettings) Validate() error {
 if s.DownloadWindow<2||s.DownloadWindow>64||s.ChatDownloadWindow<1||s.ChatDownloadWindow>s.DownloadWindow||s.HistoryPriorityAgeSeconds<60||s.HistoryPriorityAgeSeconds>3600{
  return errors.New("invalid admission settings")
 }
 return nil
}
type settingsReader interface{
 QueryRow(context.Context,string,...any) pgx.Row
}
func LoadAdmissionSettings(ctx context.Context,db settingsReader)(AdmissionSettings,error){
 s:=DefaultAdmissionSettings()
 var data []byte
 err:=db.QueryRow(ctx,"SELECT value FROM system_settings WHERE key='download_admission'").Scan(&data)
 if errors.Is(err,pgx.ErrNoRows){return s,nil}
 if err!=nil{return s,err}
 if err=json.Unmarshal(data,&s);err!=nil{return s,err}
 return s,s.Validate()
}
func SaveAdmissionSettings(ctx context.Context,pool *pgxpool.Pool,s AdmissionSettings)error{
 if err:=s.Validate();err!=nil{return err}
 data,err:=json.Marshal(s);if err!=nil{return err}
 _,err=pool.Exec(ctx,`INSERT INTO system_settings(key,value) VALUES('download_admission',$1::jsonb)
 ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value,updated_at=now()`,string(data))
 return err
}
