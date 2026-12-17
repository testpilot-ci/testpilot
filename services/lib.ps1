# Shared by the service scripts for a Windows host, as lib.sh is by the
# others. Each sets $header to the name and value of the header that carries
# its token, and makes its requests with call. They need nothing but the
# Windows PowerShell that every Windows has.
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Net.Http
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
$client = New-Object Net.Http.HttpClient
$client.Timeout = [TimeSpan]::FromSeconds(30)

# A script says what went wrong on one line of its errors, and fails. Each
# has trap { fail $_ } at its top, so that nothing else fails another way.
function fail([string]$Why, [int]$Code = 1) { [Console]::Error.WriteLine($Why); exit $Code }
function setting([string]$Name, [string]$Why) {
  $v = [Environment]::GetEnvironmentVariable($Name)
  if (-not $v) { fail "set $Name to $Why" }
  $v
}

# call makes a request and gives its status and body. A body that is a
# hashtable is sent as a form, and a string as JSON. A service that has had
# too many requests answers 429, and call then prints the line that tells
# Testpilot so, with the seconds to stay away if Retry-After gives them.
# Testpilot does the waiting.
function call([string]$Method, [string]$Url, $Body) {
  $request = New-Object Net.Http.HttpRequestMessage ([Net.Http.HttpMethod]::new($Method)), $Url
  $null = $request.Headers.TryAddWithoutValidation($header[0], $header[1])
  if ($Body -is [hashtable]) {
    $form = New-Object 'Collections.Generic.List[Collections.Generic.KeyValuePair[string,string]]'
    foreach ($k in $Body.Keys) { $form.Add((New-Object 'Collections.Generic.KeyValuePair[string,string]' $k, $Body[$k])) }
    $request.Content = New-Object Net.Http.FormUrlEncodedContent (, $form)
  } elseif ($null -ne $Body) {
    $request.Content = New-Object Net.Http.StringContent $Body, ([Text.Encoding]::UTF8), 'application/json'
    # Some services take application/json and nothing after it.
    $request.Content.Headers.ContentType.CharSet = $null
  }
  try {
    $answer = $client.SendAsync($request).GetAwaiter().GetResult()
  } catch {
    fail "$Method $Url failed, $($_.Exception.GetBaseException().Message)"
  }
  $status = [int]$answer.StatusCode
  if ($status -eq 429) {
    $after = $answer.Headers.RetryAfter
    $secs = if ($after -and $null -ne $after.Delta) { [int]$after.Delta.TotalSeconds } else { '' }
    [Console]::Error.WriteLine("::testpilot:: WAIT=$secs")
  }
  [pscustomobject]@{ Status = $status; Body = $answer.Content.ReadAsStringAsync().GetAwaiter().GetResult() }
}

# need fails unless the answer was a success, as curl -f does, naming who
# answered.
function need($Answer, [string]$Who) {
  if ($Answer.Status -lt 200 -or $Answer.Status -ge 300) { fail "$Who answered $($Answer.Status)" }
  $Answer
}
