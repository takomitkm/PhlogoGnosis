#include <stdio.h>
#include <stdint.h>

typedef struct { const char *data; int32_t len; } phlogo_string_view;

extern void* phlogo_version(void);
extern void phlogo_free_string(void*);
extern void* phlogo_score_components_json(const char*, const char*);

int main(void) {
    char *v = (char*)phlogo_version();
    printf("version=%s\n", v);
    phlogo_free_string(v);
    char *r = (char*)phlogo_score_components_json("[10,20,30]", "{\"rtt\":1}");
    printf("result=%s\n", r);
    phlogo_free_string(r);
    return 0;
}
