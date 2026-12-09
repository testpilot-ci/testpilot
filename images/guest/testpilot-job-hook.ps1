# The runner calls this as a job starts. It saves which job this machine is
# running, for testpilot's run log.
$keys = 'REPOSITORY','WORKFLOW','JOB','RUN_ID','RUN_ATTEMPT','SHA','REF','ACTOR','EVENT_NAME','SERVER_URL'
$lines = foreach ($k in $keys) { "::testpilot:: $k=" + [Environment]::GetEnvironmentVariable("GITHUB_$k") }
Set-Content -Path C:\testpilot\job.tmp -Value $lines
Move-Item -Force C:\testpilot\job.tmp C:\testpilot\job.txt
