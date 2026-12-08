// Package backup faz o backup dos bancos, dos volumes e do estado do cais e o leva pro
// Google Drive ou pro OneDrive (Store).
//
// Cada backup e um arquivo (cais-<host>-<data>.tar.gz.age): um tar
// compactado com os dumps (postgres/<db>.sql, mysql/<db>.sql) e o estado do
// cais (state/: config, apps sem o codigo, secrets), criptografado com age
// pra uma chave publica. A privada fica fora da VPS: quem invade a VPS nao
// abre os backups que ja estao no Drive. Decisoes:
//
//   - Os volumes vao so no que mudou: volumes/<app>.json no backup do dia
//     (Manifest) lista os arquivos, e o conteudo fica em pacotes
//     (dados-*.tar.gz.age, Copier) que varios backups usam. O Index, na VPS,
//     sabe o que ha em cada pacote e quais ja podem sair (Garbage).
//   - Dumps e estado inteiros todo dia: um arquivo, que nao depende de outro.
//   - O dump roda dentro do container do banco (docker exec pg_dump /
//     mysqldump): a VPS nao precisa dos clientes instalados, e a versao do
//     dump e a do servidor.
//   - Cada dump passa por um arquivo temporario (o tar precisa do tamanho
//     antes do conteudo) numa pasta 0700 do root, apagada no fim.
//   - Drive com o escopo drive.file e OneDrive com Files.ReadWrite.AppFolder:
//     o cais so ve o que ele mesmo criou (a pasta de backups), nada mais da
//     nuvem da pessoa.
//   - Login pelo fluxo de dispositivo (codigo + google.com/device ou
//     microsoft.com/devicelogin): funciona pela TUI via SSH sem colar nada
//     de volta.
package backup
