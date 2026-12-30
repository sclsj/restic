#include <libproc.h>
#include <sys/resource.h>
#include <stdint.h>
int sample(int pid, uint64_t *out) {
    struct rusage_info_v2 x = {0};
    if (proc_pid_rusage(pid, RUSAGE_INFO_V2, (rusage_info_t *)&x)) return -1;
    out[0] = x.ri_diskio_bytesread;
    out[1] = x.ri_diskio_byteswritten;
    return 0;
}
