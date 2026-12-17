# Gets jobs from any service that answers three web requests, described in
# testpilot help services, on a Windows host, as http.sh does on the others.
# Settings are SERVICE_URL and SERVICE_TOKEN.
trap { fail $_ }
. "$PSScriptRoot\lib.ps1"
$url = (setting SERVICE_URL 'the address of the service').TrimEnd('/') + '/runners'
$header = 'Authorization', "Bearer $env:SERVICE_TOKEN"

switch ($args[0]) {
  'start' { (need (call POST $url @{ name = $env:TESTPILOT_NAME; labels = $env:TESTPILOT_LABELS }) 'the service').Body }
  'stop' {
    $status = (call DELETE "$url/$env:TESTPILOT_NAME").Status
    if (($status -lt 200 -or $status -ge 300) -and $status -ne 404) { fail "the service answered $status" }
  }
  'check' { $null = need (call GET $url) 'the service'; "The service at $url answers." }
  default { fail 'usage: http.ps1 start|stop|check' 2 }
}
