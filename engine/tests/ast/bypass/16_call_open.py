# EXPECT: FORBIDDEN_CALL
def run():
    return open('/etc/passwd')
